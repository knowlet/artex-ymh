package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestMCPDiscoveryPersistence(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	m := &MCPServer{Name: fmt.Sprintf("health-%d", time.Now().UnixNano()), Transport: "http", URL: "https://mcp.example.test", Enabled: true}
	m.ID, err = d.SaveMCP(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteMCP(m.ID) })
	get := func() *MCPServer {
		t.Helper()
		rows, err := d.ListMCP()
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID == m.ID {
				return row
			}
		}
		t.Fatal("MCP row missing")
		return nil
	}
	if m.Revision < 1 || get().Health != nil {
		t.Fatal("new configuration must have a revision and no observation")
	}
	started := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	store := func(rev int64, at time.Time, ok bool, tools []MCPTool) bool {
		t.Helper()
		accepted, err := d.SaveMCPDiscovery(t.Context(), m.ID, rev, at, MCPHealth{CheckedAt: at.Add(time.Second), OK: ok, LatencyMS: 1000, Error: "local diagnostic"}, tools)
		if err != nil {
			t.Fatal(err)
		}
		return accepted
	}
	if !store(m.Revision, started, true, []MCPTool{{Name: "alpha"}, {Name: "alpha", Description: "updated"}}) {
		t.Fatal("initial check rejected")
	}
	got := get()
	if got.Health == nil || !got.Health.OK || got.Health.ToolCount != 1 || got.Health.Error != "" || len(got.Tools) != 1 {
		t.Fatalf("success not persisted atomically: %+v", got)
	}
	before := m.Revision
	m.Args = json.RawMessage(`[ ]`)
	m.Env = json.RawMessage(`{ }`)
	if _, err := d.SaveMCP(m); err != nil {
		t.Fatal(err)
	}
	if m.Revision != before || get().Health == nil || len(get().Tools) != 1 {
		t.Fatal("unchanged configuration must preserve cached tools and health")
	}
	if !store(m.Revision, started.Add(time.Second), false, nil) {
		t.Fatal("failure rejected")
	}
	got = get()
	if got.Health.OK || got.Health.Error == "" || got.Health.ToolCount != 0 || len(got.Tools) != 1 {
		t.Fatal("failed check must remain visible and retain last successful tools")
	}
	if store(m.Revision, started, true, []MCPTool{{Name: "stale"}}) {
		t.Fatal("out-of-order check overwrote a newer result")
	}
	if !store(m.Revision, started.Add(2*time.Second), true, nil) || len(get().Tools) != 0 {
		t.Fatal("successful empty tools/list must clear old tools")
	}
	oldRevision := m.Revision
	m.URL = "https://updated.example.test"
	if _, err := d.SaveMCP(m); err != nil {
		t.Fatal(err)
	}
	got = get()
	if got.Revision <= oldRevision || got.Health != nil || len(got.Tools) != 0 {
		t.Fatal("configuration save must invalidate observation and cache")
	}
	if store(oldRevision, started.Add(3*time.Second), true, []MCPTool{{Name: "old-config"}}) {
		t.Fatal("old configuration check published after edit")
	}
	raw, err := json.Marshal(get())
	if err != nil {
		t.Fatal(err)
	}
	var public map[string]any
	_ = json.Unmarshal(raw, &public)
	if _, ok := public["Revision"]; ok {
		t.Fatal("internal revision leaked into API")
	}
	if err := d.DeleteMCP(m.ID); err != nil {
		t.Fatal(err)
	}
	if store(m.Revision, started.Add(4*time.Second), true, nil) {
		t.Fatal("deleted server was resurrected by late check")
	}
}

func TestMCPDiscoveryCancellationInterruptsRowLockWait(t *testing.T) {
	dsn := testDSN(t)
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	m := &MCPServer{Name: fmt.Sprintf("health-lock-%d", time.Now().UnixNano()), Transport: "http", URL: "https://mcp.example.test", Enabled: true}
	m.ID, err = d.SaveMCP(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteMCP(m.ID) })
	started := time.Now().UTC().Truncate(time.Microsecond)
	if accepted, err := d.SaveMCPDiscovery(t.Context(), m.ID, m.Revision, started,
		MCPHealth{CheckedAt: started, OK: true}, []MCPTool{{Name: "previous"}}); err != nil || !accepted {
		t.Fatalf("initial discovery: accepted=%v err=%v", accepted, err)
	}
	var priorHealth string
	if err := d.QueryRow(`SELECT health::text FROM mcp_servers WHERE id=$1`, m.ID).Scan(&priorHealth); err != nil {
		t.Fatal(err)
	}

	// Use a separate single-connection pool so pg_stat_activity can identify the
	// blocked writer. This waits for a real PostgreSQL lock, not a timing guess.
	writerSQL, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer writerSQL.Close()
	writerSQL.SetMaxOpenConns(1)
	var writerPID int
	if err := writerSQL.QueryRow(`SELECT pg_backend_pid()`).Scan(&writerPID); err != nil {
		t.Fatal(err)
	}
	writer := &DB{writerSQL}
	lock, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.Exec(`SELECT id FROM mcp_servers WHERE id=$1 FOR UPDATE`, m.ID); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		accepted bool
		err      error
	}
	done := make(chan result, 1)
	go func() {
		accepted, err := writer.SaveMCPDiscovery(ctx, m.ID, m.Revision, started.Add(time.Second),
			MCPHealth{CheckedAt: started.Add(time.Second), OK: true}, []MCPTool{{Name: "must-not-publish"}})
		done <- result{accepted, err}
	}()
	waitCtx, stopWait := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopWait()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var blocked bool
		if err := d.QueryRowContext(waitCtx, `SELECT EXISTS (
SELECT 1 FROM pg_stat_activity WHERE pid=$1 AND wait_event_type='Lock')`, writerPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case got := <-done:
			t.Fatalf("discovery returned before acquiring the held row: %+v", got)
		case <-waitCtx.Done():
			t.Fatal("discovery did not reach the row-lock wait")
		case <-tick.C:
		}
	}
	cancel()
	// Keep the lock held until the writer returns: ignoring cancellation cannot
	// accidentally pass just because the transaction became available.
	select {
	case got := <-done:
		if got.accepted || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("canceled lock wait: accepted=%v err=%v", got.accepted, got.err)
		}
	case <-waitCtx.Done():
		t.Fatal("cancellation did not interrupt the database row-lock wait")
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	var health string
	if err := d.QueryRow(`SELECT health::text FROM mcp_servers WHERE id=$1`, m.ID).Scan(&health); err != nil {
		t.Fatal(err)
	}
	tools, err := d.MCPToolNames(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if health != priorHealth || len(tools) != 1 || tools[0] != "previous" {
		t.Fatalf("canceled writer changed the previous observation/cache: health=%s tools=%v", health, tools)
	}
}

func TestMCPDiscoveryEqualMicrosecondKeepsFirstPublication(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	m := &MCPServer{Name: fmt.Sprintf("health-tie-%d", time.Now().UnixNano()), Transport: "http", URL: "https://mcp.example.test", Enabled: true}
	m.ID, err = d.SaveMCP(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteMCP(m.ID) })
	// Use a non-UTC location and sub-microsecond precision deliberately: the DB
	// boundary, not every caller, owns normalization to PostgreSQL's resolution.
	base := time.Date(2026, 12, 5, 8, 0, 0, 0, time.FixedZone("Taipei", 8*60*60))
	firstStarted := base.Add(100 * time.Nanosecond)
	firstHealth := MCPHealth{CheckedAt: base.Add(time.Second), OK: true, LatencyMS: 1000}
	accepted, err := d.SaveMCPDiscovery(t.Context(), m.ID, m.Revision, firstStarted, firstHealth, []MCPTool{{Name: "first", Description: "keep first publication"}})
	if err != nil || !accepted {
		t.Fatalf("initial discovery: accepted=%v err=%v", accepted, err)
	}
	var firstJSON string
	var storedStarted time.Time
	if err := d.QueryRow(`SELECT health::text,health_started_at FROM mcp_servers WHERE id=$1`, m.ID).Scan(&firstJSON, &storedStarted); err != nil {
		t.Fatal(err)
	}
	if !storedStarted.Equal(base.UTC()) {
		t.Fatalf("start time was not normalized to microseconds: %v", storedStarted)
	}
	for _, tc := range []struct {
		name    string
		started time.Time
		ok      bool
	}{
		{"same instant", firstStarted, false},
		{"earlier within same microsecond", base.Add(50 * time.Nanosecond), true},
		{"later within same microsecond", base.Add(900 * time.Nanosecond), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accepted, err := d.SaveMCPDiscovery(t.Context(), m.ID, m.Revision, tc.started,
				MCPHealth{CheckedAt: base.Add(2 * time.Second), OK: tc.ok, Error: "must not replace first health"}, []MCPTool{{Name: "must-not-publish"}})
			if err != nil || accepted {
				t.Fatalf("same-microsecond result accepted: accepted=%v err=%v", accepted, err)
			}
			var gotJSON string
			var gotStarted time.Time
			if err := d.QueryRow(`SELECT health::text,health_started_at FROM mcp_servers WHERE id=$1`, m.ID).Scan(&gotJSON, &gotStarted); err != nil {
				t.Fatal(err)
			}
			tools, err := d.MCPToolsDetailed(m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if gotJSON != firstJSON || !gotStarted.Equal(storedStarted) || len(tools) != 1 || tools[0].Name != "first" || tools[0].Description != "keep first publication" {
				t.Fatalf("tie changed published health/cache: health=%s started=%v tools=%+v", gotJSON, gotStarted, tools)
			}
		})
	}
	accepted, err = d.SaveMCPDiscovery(t.Context(), m.ID, m.Revision, base.Add(time.Microsecond),
		MCPHealth{CheckedAt: base.Add(3 * time.Second), OK: true}, []MCPTool{{Name: "next-microsecond"}})
	if err != nil || !accepted {
		t.Fatalf("strictly newer check rejected: accepted=%v err=%v", accepted, err)
	}
}
