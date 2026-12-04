package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Startup enumerates every MCP, so it must never use the application's DSN or
// fall back to public tables. Use the existing explicit disposable-test DSN and
// a fresh schema containing only the MCP tables needed by these tests.
func startupMCPHealthPG(t *testing.T) *Manager {
	t.Helper()
	dsn := os.Getenv("ARTEX_AUTH_TEST_DSN")
	if dsn == "" {
		t.Skip("ARTEX_AUTH_TEST_DSN is unset; isolated PostgreSQL test not run")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid isolated PostgreSQL configuration")
	}
	cfg.ConnectTimeout = 5 * time.Second
	cfg.RuntimeParams["statement_timeout"] = "5000"
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	schema := fmt.Sprintf("mcp_health_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.ExecContext(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error("remove isolated MCP schema:", err)
		}
	})
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = pool.Close() })
	pg := &db.DB{DB: pool}
	raw, err := os.ReadFile("../db/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	// Execute the production MCP table definitions and column migrations, without
	// application seeds, triggers, or tables from any other schema.
	source := string(raw)
	for _, bounds := range [][2]string{
		{"CREATE TABLE IF NOT EXISTS mcp_servers (", "\nDROP TRIGGER IF EXISTS trg_mcp_upd"},
		{"CREATE TABLE IF NOT EXISTS mcp_tools_cache (", "\n-- ====================================================================="},
	} {
		start := strings.Index(source, bounds[0])
		if start < 0 {
			t.Fatalf("MCP table definition missing: %s", bounds[0])
		}
		end := strings.Index(source[start:], bounds[1])
		if end < 0 {
			t.Fatalf("MCP table definition incomplete: %s", bounds[0])
		}
		if _, err := pg.ExecContext(ctx, source[start:start+end]); err != nil {
			t.Fatal(err)
		}
	}
	// DeleteMCP also removes visibility references; no agent fixtures are needed.
	if _, err := pg.ExecContext(ctx, `CREATE TABLE agent_visibility (resource_kind text NOT NULL, resource_id bigint NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	return &Manager{pg: pg}
}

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
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := &Server{m: startupMCPHealthPG(t), ctx: ctx}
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

func TestMCPHealthCheckErrorCategoriesDoNotExposeCause(t *testing.T) {
	const local = "MCP 本地命令无法启动，请检查命令路径、安装状态与执行权限"
	const timeout = "MCP 连接超时，请检查服务状态与网络"
	for _, tc := range []struct {
		name  string
		cause error
		want  string
	}{
		{"PATH lookup", &exec.Error{Name: "synthetic-private-command", Err: exec.ErrNotFound}, local},
		{"absolute missing executable", &fs.PathError{Op: "fork/exec", Path: "/private/synthetic-command", Err: fs.ErrNotExist}, local},
		{"relative permission denied", &fs.PathError{Op: "fork/exec", Path: "./synthetic-private-command", Err: fs.ErrPermission}, local},
		{"wrapped local startup", fmt.Errorf("synthetic-private-wrapper: %w", &fs.PathError{Op: "fork/exec", Path: "/private/synthetic-command", Err: fs.ErrPermission}), local},
		{"timeout takes precedence", &fs.PathError{Op: "fork/exec", Path: "/private/synthetic-command", Err: context.DeadlineExceeded}, timeout},
		{"remote failure", errors.New("https://user:synthetic-secret@example.test/?token=synthetic-token"), "MCP 连接失败，请检查服务地址、认证与传输配置"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mcpCheckError("连接", tc.cause).Error(); got != tc.want {
				t.Fatalf("diagnostic = %q, want safe category %q", got, tc.want)
			}
		})
	}
}
