package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

// A real initialize/tools-list exchange on loopback, without invoking any tool.
func mcpHealthFixture(t *testing.T, fail *atomic.Bool, requests *atomic.Int32, onList func()) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		requests.Add(1)
		if fail.Load() {
			http.Error(w, "synthetic-secret-header https://user:synthetic-password@example.test/?token=synthetic-query-secret", 502)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(400)
			return
		}
		if len(req.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		var result any = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}}
		if req.Method == "tools/list" {
			if onList != nil {
				onList()
			}
			result = map[string]any{"tools": []any{map[string]any{"name": "fixture", "description": "local fixture only", "inputSchema": map[string]any{"type": "object"}}}}
		} else if req.Method != "initialize" {
			t.Errorf("unexpected tool execution: %s", req.Method)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func saveHealthFixture(t *testing.T, s *Server, url string) *db.MCPServer {
	t.Helper()
	m := &db.MCPServer{Name: uniqueMCPName(t), Transport: "http", URL: url, Enabled: true}
	var err error
	m.ID, err = s.m.pg.SaveMCP(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteMCP(m.ID) })
	return m
}

func readHealthFixture(t *testing.T, s *Server, id int64) *db.MCPServer {
	t.Helper()
	list, err := s.m.pg.ListMCP()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range list {
		if m.ID == id {
			return m
		}
	}
	t.Fatal("MCP fixture missing")
	return nil
}

func TestMCPHealthDiscoveryAndFailure(t *testing.T) {
	s := &Server{m: testManagerPG(t), ctx: t.Context()}
	var fail atomic.Bool
	var requests atomic.Int32
	remote := mcpHealthFixture(t, &fail, &requests, nil)
	m := saveHealthFixture(t, s, remote.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.discoverAndCacheMCP(ctx, m); err != nil {
		t.Fatal(err)
	}
	before := readHealthFixture(t, s, m.ID)
	if before.Health == nil || !before.Health.OK || before.Health.ToolCount != 1 || len(before.Tools) != 1 {
		t.Fatal("successful handshake/list did not publish health and tools")
	}
	fail.Store(true)
	err := s.discoverAndCacheMCP(ctx, m)
	if err == nil {
		t.Fatal("expected failed handshake")
	}
	after := readHealthFixture(t, s, m.ID)
	if after.Health == nil || after.Health.OK || len(after.Tools) != 1 {
		t.Fatal("failure must be visible without erasing cached tools")
	}
	for _, secret := range []string{"synthetic", "example.test", "token=", "user:"} {
		if strings.Contains(err.Error(), secret) || strings.Contains(after.Health.Error, secret) {
			t.Fatalf("remote body leaked through check diagnostics: %q", secret)
		}
	}
	canceled, stop := context.WithCancel(t.Context())
	stop()
	n := requests.Load()
	if err := s.discoverAndCacheMCP(canceled, m); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled discovery: %v", err)
	}
	if requests.Load() != n || !readHealthFixture(t, s, m.ID).Health.CheckedAt.Equal(after.Health.CheckedAt) {
		t.Fatal("cancellation changed the observation or contacted MCP")
	}
}

func TestMCPHealthRejectsStaleConfigurationBeforeDial(t *testing.T) {
	s := &Server{m: testManagerPG(t), ctx: t.Context()}
	var fail atomic.Bool
	var requests atomic.Int32
	remote := mcpHealthFixture(t, &fail, &requests, nil)
	m := saveHealthFixture(t, s, remote.URL)
	old := *m
	m.Enabled = false
	if _, err := s.m.pg.SaveMCP(m); err != nil {
		t.Fatal(err)
	}
	if err := s.discoverAndCacheMCP(t.Context(), &old); !errors.Is(err, errMCPCheckSuperseded) {
		t.Fatalf("stale check: %v", err)
	}
	if requests.Load() != 0 {
		t.Fatal("queued check contacted a now-disabled configuration")
	}
}

func TestMCPHealthRejectsConfigurationChangedInFlight(t *testing.T) {
	s := &Server{m: testManagerPG(t), ctx: t.Context()}
	var fail atomic.Bool
	var requests atomic.Int32
	listed := make(chan struct{})
	release := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	remote := mcpHealthFixture(t, &fail, &requests, func() {
		close(listed)
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
	m := saveHealthFixture(t, s, remote.URL)
	done := make(chan error, 1)
	go func() { done <- s.discoverAndCacheMCP(ctx, m) }()
	select {
	case <-listed:
	case <-ctx.Done():
		t.Fatal("fixture did not receive tools/list")
	}
	updated := *m
	updated.Enabled = false
	if _, err := s.m.pg.SaveMCP(&updated); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case err := <-done:
		if !errors.Is(err, errMCPCheckSuperseded) {
			t.Fatalf("late check: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("late discovery did not finish")
	}
	got := readHealthFixture(t, s, m.ID)
	if got.Health != nil || len(got.Tools) != 0 {
		t.Fatal("old endpoint's result was published after config edit")
	}
}

func TestMCPHealthStartupRechecksCachedServers(t *testing.T) {
	s := &Server{m: testManagerPG(t), ctx: t.Context()}
	var fail atomic.Bool
	var requests atomic.Int32
	remote := mcpHealthFixture(t, &fail, &requests, nil)
	m := saveHealthFixture(t, s, remote.URL)
	if _, err := s.m.pg.Exec(`INSERT INTO mcp_tools_cache(server_id,tool_name) VALUES ($1,'old-cache')`, m.ID); err != nil {
		t.Fatal(err)
	}
	s.checkMCPHealthOnStartup()
	got := readHealthFixture(t, s, m.ID)
	if requests.Load() == 0 || got.Health == nil || !got.Health.OK || len(got.Tools) != 1 || got.Tools[0] == "old-cache" {
		t.Fatal("startup trusted cached tools without checking the service")
	}
}
