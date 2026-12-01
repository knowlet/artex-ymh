package server

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestParseTimeoutCursor(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", "1", "1,-1", "1,2,3", "x,1"} {
		if _, err := parseTimeoutCursor(raw); err == nil {
			t.Fatalf("parse %q succeeded", raw)
		}
	}
	got, err := parseTimeoutCursor("1000,7")
	want := timeoutCursor{at: time.UnixMicro(1000).UTC(), id: 7}
	if err != nil || got != want {
		t.Fatalf("parse = %+v, %v; want %+v", got, err, want)
	}
	round, err := parseTimeoutCursor(formatTimeoutCursor(want))
	if err != nil || round != want {
		t.Fatalf("round trip = %+v, %v", round, err)
	}
}

func TestSchedulerTimeoutCursor(t *testing.T) {
	pg := openIsolatedSchedulerDB(t)
	const (
		t0 = int64(1_700_000_000)
	)
	base := time.Unix(t0, 0).UTC()

	t.Run("first start skips history", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		historical := insertTimeoutTask(t, pg, "old", "goal", base, false)
		sc := &Scheduler{pg: pg}
		if got := timeoutIDs(t, sc); len(got) != 0 {
			t.Fatalf("historical timeout fired: %v", got)
		}
		raw := mustSchedState(t, pg, schedKeyTimeoutCursor)
		cur, err := parseTimeoutCursor(raw)
		if err != nil || cur.id != 0 || !cur.at.After(base) {
			t.Fatalf("initial cursor = %+v, %v", cur, err)
		}
		fresh := insertTimeoutTask(t, pg, "new", "goal", cur.at.Add(time.Second), false)
		got := timeoutTasks(t, sc)
		if len(got) != 1 || got[0].ID != fresh || got[0].Description != "new" || got[0].Goal != "goal" {
			t.Fatalf("new timeout = %+v, want id %d", got, fresh)
		}
		if got := timeoutIDs(t, sc); len(got) != 0 {
			t.Fatalf("duplicate after first delivery: %v (historical %d)", got, historical)
		}
	})

	t.Run("out of order and restart", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		if err := pg.SetSchedState(schedKeyLastTimeout, "0"); err != nil {
			t.Fatal(err)
		}
		low := insertTimeoutTask(t, pg, "low", "goal", time.Time{}, false)
		high := insertTimeoutTask(t, pg, "high", "goal", base, false)
		sc := &Scheduler{pg: pg}
		if got := timeoutIDs(t, sc); len(got) != 1 || got[0] != high {
			t.Fatalf("newer id first: got %v, want [%d]", got, high)
		}
		restarted := &Scheduler{pg: pg}
		if got := timeoutIDs(t, restarted); len(got) != 0 {
			t.Fatalf("restart replayed %v", got)
		}
		if _, err := pg.Exec(`UPDATE tasks SET completed_at=$2 WHERE id=$1`, low, base.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if got := timeoutIDs(t, restarted); len(got) != 1 || got[0] != low {
			t.Fatalf("older id later: got %v, want [%d]", got, low)
		}
		if got := timeoutIDs(t, restarted); len(got) != 0 {
			t.Fatalf("duplicate poll: %v", got)
		}
	})

	t.Run("same completion time orders by id", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		if err := pg.SetSchedState(schedKeyLastTimeout, "0"); err != nil {
			t.Fatal(err)
		}
		first := insertTimeoutTask(t, pg, "a", "goal", base, false)
		second := insertTimeoutTask(t, pg, "b", "goal", base, false)
		sc := &Scheduler{pg: pg}
		if got := timeoutIDs(t, sc); len(got) != 2 || got[0] != first || got[1] != second {
			t.Fatalf("tie order = %v, want [%d %d]", got, first, second)
		}
		if got := timeoutIDs(t, &Scheduler{pg: pg}); len(got) != 0 {
			t.Fatalf("tie replayed: %v", got)
		}
	})

	t.Run("upgrade keeps unconsumed ids and archived rows", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		archived := insertTimeoutTask(t, pg, "archived", "goal", base, true)
		lateLow := insertTimeoutTask(t, pg, "late-low", "goal", base.Add(2*time.Hour), false)
		anchor := insertTimeoutTask(t, pg, "anchor", "goal", base.Add(time.Hour), false)
		after := insertTimeoutTask(t, pg, "after", "goal", base.Add(3*time.Hour), false)
		if err := pg.SetSchedState(schedKeyLastTimeout, fmt.Sprint(anchor)); err != nil {
			t.Fatal(err)
		}
		sc := &Scheduler{pg: pg}
		if got := timeoutIDs(t, sc); len(got) != 2 || got[0] != lateLow || got[1] != after {
			t.Fatalf("upgrade delivery = %v, want [%d %d]", got, lateLow, after)
		}
		if _, err := pg.Exec(`UPDATE tasks SET deleted_at=NULL WHERE id=$1`, archived); err != nil {
			t.Fatal(err)
		}
		if got := timeoutIDs(t, &Scheduler{pg: pg}); len(got) != 0 {
			t.Fatalf("restored archived timeout fired: %v", got)
		}
	})

	t.Run("missing legacy row does not replay", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		old := insertTimeoutTask(t, pg, "old", "goal", base, false)
		if err := pg.SetSchedState(schedKeyLastTimeout, "999999999"); err != nil {
			t.Fatal(err)
		}
		sc := &Scheduler{pg: pg}
		if got := timeoutIDs(t, sc); len(got) != 0 {
			t.Fatalf("missing legacy row replayed %v", got)
		}
		cur := mustCursor(t, pg)
		if cur.id != 0 || !cur.at.After(base) {
			t.Fatalf("missing-row cursor = %+v", cur)
		}
		fresh := insertTimeoutTask(t, pg, "fresh", "goal", cur.at.Add(time.Second), false)
		if got := timeoutIDs(t, sc); len(got) != 1 || got[0] != fresh {
			t.Fatalf("timeout after missing-row cursor = %v, want [%d] (old %d)", got, fresh, old)
		}
	})

	t.Run("failed save keeps the first cutoff", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		anchorAt := base
		anchor := insertTimeoutTask(t, pg, "anchor", "goal", anchorAt, false)
		if err := pg.SetSchedState(schedKeyLastTimeout, fmt.Sprint(anchor)); err != nil {
			t.Fatal(err)
		}
		sc := &Scheduler{pg: pg}
		cur, err := sc.initialTimeoutCursor()
		if err != nil {
			t.Fatal(err)
		}
		if cur.id != anchor || !cur.at.Equal(anchorAt) {
			t.Fatalf("resolved cursor = %+v, want %s id %d", cur, anchorAt, anchor)
		}
		if _, err := pg.Exec(`UPDATE tasks SET completed_at=NULL WHERE id=$1`, anchor); err != nil {
			t.Fatal(err)
		}
		victim := insertTimeoutTask(t, pg, "victim", "goal", anchorAt.Add(time.Hour), false)
		if err := sc.ensureTimeoutCursor(); err != nil {
			t.Fatal(err)
		}
		if raw := mustSchedState(t, pg, schedKeyTimeoutCursor); raw != formatTimeoutCursor(cur) {
			t.Fatalf("stored cursor = %q, want %q", raw, formatTimeoutCursor(cur))
		}
		if got := timeoutIDs(t, sc); len(got) != 1 || got[0] != victim {
			t.Fatalf("timeout during a failed save = %v, want [%d]", got, victim)
		}
	})

	t.Run("invalid cursor fails closed", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		id := insertTimeoutTask(t, pg, "ready", "goal", base, false)
		for _, raw := range []string{"null", "[]"} {
			if err := pg.SetSchedState(schedKeyTimeoutCursor, raw); err != nil {
				t.Fatal(err)
			}
			sc := &Scheduler{pg: pg}
			if got := timeoutIDs(t, sc); len(got) != 0 {
				t.Fatalf("cursor %q delivered %v", raw, got)
			}
			if got := mustSchedState(t, pg, schedKeyTimeoutCursor); got != raw {
				t.Fatalf("cursor %q was rewritten to %q", raw, got)
			}
		}
		if err := pg.SetSchedState(schedKeyLastTimeout, "nope"); err != nil {
			t.Fatal(err)
		}
		if _, err := pg.Exec(`DELETE FROM scheduler_state WHERE key=$1`, schedKeyTimeoutCursor); err != nil {
			t.Fatal(err)
		}
		if got := timeoutIDs(t, &Scheduler{pg: pg}); len(got) != 0 {
			t.Fatalf("invalid legacy watermark delivered %v", got)
		}
		if n := schedStateCount(t, pg, schedKeyTimeoutCursor); n != 0 {
			t.Fatalf("invalid legacy watermark wrote a cursor (%d rows) for task %d", n, id)
		}
	})

	t.Run("null completed_at is not a cursor position", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		if err := pg.SetSchedState(schedKeyLastTimeout, "0"); err != nil {
			t.Fatal(err)
		}
		id := insertTimeoutTask(t, pg, "unstamped", "goal", time.Time{}, false)
		sc := &Scheduler{pg: pg}
		if got := timeoutIDs(t, sc); len(got) != 0 {
			t.Fatalf("NULL completed_at fired: %v", got)
		}
		if _, err := pg.Exec(`UPDATE tasks SET completed_at=$2 WHERE id=$1`, id, base); err != nil {
			t.Fatal(err)
		}
		if got := timeoutIDs(t, sc); len(got) != 1 || got[0] != id {
			t.Fatalf("stamp after NULL = %v, want [%d]", got, id)
		}
	})

	t.Run("later stamp fires once", func(t *testing.T) {
		resetSchedulerFixtures(t, pg)
		if err := pg.SetSchedState(schedKeyLastTimeout, "0"); err != nil {
			t.Fatal(err)
		}
		id := insertTimeoutTask(t, pg, "again", "goal", base, false)
		sc := &Scheduler{pg: pg}
		if got := timeoutIDs(t, sc); len(got) != 1 || got[0] != id {
			t.Fatalf("first stamp = %v", got)
		}
		if _, err := pg.Exec(`UPDATE tasks SET completed_at=$2 WHERE id=$1`, id, base.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if got := timeoutIDs(t, sc); len(got) != 1 || got[0] != id {
			t.Fatalf("moved stamp = %v, want [%d]", got, id)
		}
		if got := timeoutIDs(t, sc); len(got) != 0 {
			t.Fatalf("moved stamp replayed: %v", got)
		}
	})
}

func openIsolatedSchedulerDB(t *testing.T) *db.DB {
	t.Helper()
	dsn, _, err := db.DSN()
	if err != nil {
		t.Skipf("no database config: %v", err)
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Close(); err != nil {
			t.Errorf("close admin db: %v", err)
		}
	})
	if err := admin.Ping(); err != nil {
		t.Fatal(err)
	}
	before, havePublic := publicSchedulerDigest(t, admin)
	schema := fmt.Sprintf("sched_timeout_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
		if !havePublic {
			return
		}
		after, _ := publicSchedulerDigest(t, admin)
		if before != after {
			t.Errorf("public scheduler_state changed: %q -> %q", before, after)
		}
	})
	if _, err := admin.Exec(`CREATE TABLE ` + schema + `.scheduler_state (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(`CREATE TABLE ` + schema + `.tasks (
		id BIGSERIAL PRIMARY KEY,
		description TEXT NOT NULL,
		goal TEXT NOT NULL,
		status TEXT NOT NULL,
		deleted_at TIMESTAMPTZ,
		completed_at TIMESTAMPTZ
	)`); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("close isolated db: %v", err)
		}
	})
	pg := &db.DB{DB: pool}
	var current string
	if err := pg.QueryRow(`SELECT current_schema()`).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != schema {
		t.Fatalf("current_schema = %q, want %q", current, schema)
	}
	return pg
}

func publicSchedulerDigest(t *testing.T, admin *sql.DB) (string, bool) {
	t.Helper()
	var rel sql.NullString
	if err := admin.QueryRow(`SELECT to_regclass('public.scheduler_state')::text`).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	if !rel.Valid {
		return "", false
	}
	var digest string
	err := admin.QueryRow(`SELECT coalesce(md5(string_agg(key || '=' || value, ',' ORDER BY key)), '') FROM public.scheduler_state`).Scan(&digest)
	if err != nil {
		t.Fatal(err)
	}
	return digest, true
}

func resetSchedulerFixtures(t *testing.T, pg *db.DB) {
	t.Helper()
	if _, err := pg.Exec(`DELETE FROM tasks`); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Exec(`DELETE FROM scheduler_state`); err != nil {
		t.Fatal(err)
	}
}

func insertTimeoutTask(t *testing.T, pg *db.DB, description, goal string, completed time.Time, archived bool) int64 {
	t.Helper()
	var completedAt any
	if !completed.IsZero() {
		completedAt = completed
	}
	var deletedAt any
	if archived {
		deletedAt = time.Unix(0, 0).UTC()
	}
	var id int64
	err := pg.QueryRow(`INSERT INTO tasks(description, goal, status, completed_at, deleted_at)
VALUES ($1, $2, 'timeout', $3, $4) RETURNING id`, description, goal, completedAt, deletedAt).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func timeoutTasks(t *testing.T, sc *Scheduler) []db.TimeoutTask {
	t.Helper()
	return sc.newTaskTimeouts()
}

func timeoutIDs(t *testing.T, sc *Scheduler) []int64 {
	t.Helper()
	events := timeoutTasks(t, sc)
	out := make([]int64, 0, len(events))
	for _, event := range events {
		out = append(out, event.ID)
	}
	return out
}

func mustSchedState(t *testing.T, pg *db.DB, key string) string {
	t.Helper()
	raw, err := pg.GetSchedState(key)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustCursor(t *testing.T, pg *db.DB) timeoutCursor {
	t.Helper()
	cur, err := parseTimeoutCursor(mustSchedState(t, pg, schedKeyTimeoutCursor))
	if err != nil {
		t.Fatal(err)
	}
	return cur
}

func schedStateCount(t *testing.T, pg *db.DB, key string) int {
	t.Helper()
	var n int
	if err := pg.QueryRow(`SELECT count(*) FROM scheduler_state WHERE key=$1`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
