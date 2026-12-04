package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func newTaskReportManager(t *testing.T) *Manager {
	t.Helper()
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		if os.Getenv("ARTEX_PG_DSN") != "" {
			t.Fatalf("configured PostgreSQL unavailable: %v", err)
		}
		t.Skipf("postgres unavailable: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func newTaskReportTask(t *testing.T, m *Manager, name string, opts db.TaskCreateOptions) *Task {
	t.Helper()
	task, err := m.CreateTaskWithOptions(name, "人工指定的原始目标", opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) })
	return task
}

func requestTaskReport(s *Server, taskID string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.getReport(rec, httptest.NewRequest(http.MethodGet, "/api/report?task="+taskID, nil))
	return rec
}

func TestTaskReportUsesTaskAndDirectSourceCoverage(t *testing.T) {
	m := newTaskReportManager(t)
	grand := newTaskReportTask(t, m, "indirect source", db.TaskCreateOptions{})
	source := newTaskReportTask(t, m, "direct source", db.TaskCreateOptions{SourceTaskIDs: []int64{mustTaskID(t, grand.ID)}})
	current := newTaskReportTask(t, m, "current report", db.TaskCreateOptions{SourceTaskIDs: []int64{mustTaskID(t, source.ID)}})
	other := newTaskReportTask(t, m, "unrelated task", db.TaskCreateOptions{})
	assets := m.Assets()
	var assetIDs []int64
	t.Cleanup(func() { _, _ = assets.DeleteByIDs(assetIDs) })
	addAsset := func(task *Task, label string, scoped, fact bool) {
		t.Helper()
		tid := mustTaskID(t, task.ID)
		domain := fmt.Sprintf("report-%s-%d.invalid", label, tid)
		id, err := assets.UpsertRootDomain(db.UpsertRootDomainReq{Domain: domain, TaskID: tid})
		if err != nil {
			t.Fatal(err)
		}
		assetIDs = append(assetIDs, id)
		if scoped {
			if _, err := assets.AddAgentScope(tid, "root_domain", domain, "test", "agent"); err != nil {
				t.Fatal(err)
			}
		}
		if fact {
			if _, err := task.Store.AddNode(db.KindFact, map[string]any{"summary": "recorded fact"}, 0, "confirmed", "test", []int64{id}); err != nil {
				t.Fatal(err)
			}
		}
	}
	addAsset(grand, "grand", true, true)
	addAsset(source, "source-tested", true, true)
	addAsset(source, "source-untested", true, false)
	addAsset(source, "source-anchor-only", false, true)
	addAsset(current, "own", true, true)
	addAsset(other, "unrelated", true, true)
	for _, item := range []struct {
		text, state string
	}{
		{"已核对的目标", "met"}, {"等待核对的目标", "open"}, {"主动放弃的目标", "abandoned"},
	} {
		if _, err := current.Store.AddNode(db.KindGoal, map[string]any{"text": item.text, "criteria": "有可核对的记录"}, 0, item.state, "test", nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := current.Store.AddNode(db.KindGoal, map[string]any{"text": 42}, 0, "met", "test", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Store.AddGoal(map[string]any{"text": "source-only goal"}, "test"); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		task *Task
		name string
	}{
		{current, "current finding"}, {source, "source-only finding"},
	} {
		if _, err := item.task.Store.AddNode(db.KindFinding, map[string]any{"name": item.name, "severity": "low", "summary": "recorded finding"}, 0, "confirmed", "test", nil); err != nil {
			t.Fatal(err)
		}
	}
	beforeStatus := m.TaskStatus(current.ID)
	rec := requestTaskReport(&Server{m: m}, current.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/markdown; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	md := rec.Body.String()
	for _, want := range []string{
		"目标总数：**4**；记录为已达成：**1**；未达成：**1**；已放弃：**1**；状态未知：**1**",
		"[已放弃] 主动放弃的目标",
		"验收标准：有可核对的记录", "本报告不代表任务全部完成",
		"- 资产：root\\_domain 4", "关联资产：**4**；有事实记录：**3**；无事实记录：**1**",
		"| root\\_domain | 4 | 3 | 1 |", "current finding",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q:\n%s", want, md)
		}
	}
	for _, forbidden := range []string{"source-only finding", "source-only goal", "root\\_domain 6"} {
		if strings.Contains(md, forbidden) {
			t.Errorf("unrelated records leaked: %q:\n%s", forbidden, md)
		}
	}
	if got := m.TaskStatus(current.ID); got != beforeStatus {
		t.Fatalf("read-only report changed lifecycle: %q -> %q", beforeStatus, got)
	}
}

func TestTaskReportPagesAllGoalsAndFindings(t *testing.T) {
	m := newTaskReportManager(t)
	task := newTaskReportTask(t, m, "large report", db.TaskCreateOptions{})
	// The oldest open goal must survive paging beyond the previous 1,000-row
	// cap, otherwise this fixture would incorrectly appear entirely completed.
	if _, err := m.pg.Exec(`INSERT INTO exploration_nodes(exploration_id, kind, payload, priority, state, origin)
SELECT $1, 'goal', jsonb_build_object('text', CASE WHEN i=1 THEN 'oldest open goal' ELSE 'goal ' || i::text END),
       0, CASE WHEN i=1 THEN 'open' ELSE 'met' END, 'test'
FROM generate_series(1,1005) AS i`, task.ExpID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.Exec(`INSERT INTO exploration_nodes(exploration_id, kind, payload, priority, state, origin)
SELECT $1, 'finding', jsonb_build_object('name', CASE WHEN i=1 THEN 'oldest finding' ELSE 'finding ' || i::text END, 'severity', 'low'),
       0, 'confirmed', 'test'
FROM generate_series(1,1005) AS i`, task.ExpID); err != nil {
		t.Fatal(err)
	}
	rec := requestTaskReport(&Server{m: m}, task.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{
		"目标总数：**1005**；记录为已达成：**1004**；未达成：**1**",
		"oldest open goal", "oldest finding", "确认发现：**1005** 个",
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("large report omitted %q", want)
		}
	}
}

func TestTaskReportPagesBigintNodeIDs(t *testing.T) {
	m := newTaskReportManager(t)
	task := newTaskReportTask(t, m, "bigint report cursor", db.TaskCreateOptions{})
	// Explicit IDs in a task-specific range exercise a second page above int32
	// without advancing the shared sequence or requiring billions of rows.
	const nodeCount = 503
	baseID := int64(1)<<32 + task.ExpID*1024
	if _, err := m.pg.Exec(`INSERT INTO exploration_nodes(id,exploration_id,kind,payload,state)
SELECT $2::bigint+i, $1,
       CASE WHEN i%2=1 THEN 'goal' ELSE 'finding' END,
       CASE WHEN i%2=1
            THEN jsonb_build_object('text',CASE WHEN i=1 THEN 'oldest bigint goal' ELSE 'goal ' || i::text END)
            ELSE jsonb_build_object('name',CASE WHEN i=2 THEN 'oldest bigint finding' ELSE 'finding ' || i::text END,'severity','low') END,
       CASE WHEN i=1 THEN 'open' WHEN i%2=1 THEN 'met' ELSE 'confirmed' END
FROM generate_series(1,$3) AS i`, task.ExpID, baseID, nodeCount); err != nil {
		t.Fatal(err)
	}
	findings, goals, err := task.Store.TaskReportNodes(t.Context())
	if err != nil {
		t.Fatalf("paginating bigint node IDs: %v", err)
	}
	if len(findings) != 251 || len(goals) != 252 ||
		findings[len(findings)-1].ID != baseID+2 || goals[len(goals)-1].ID != baseID+1 {
		t.Fatalf("bigint pagination omitted or duplicated records: findings=%d goals=%d", len(findings), len(goals))
	}
	rec := requestTaskReport(&Server{m: m}, task.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"oldest bigint goal", "oldest bigint finding", "目标总数：**252**", "确认发现：**251** 个"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("bigint report omitted %q", want)
		}
	}
}

func TestTaskReportCoverageDisabledAndNoGoals(t *testing.T) {
	m := newTaskReportManager(t)
	disabled := false
	task := newTaskReportTask(t, m, "disabled coverage", db.TaskCreateOptions{CoverageEnabled: &disabled})
	rec := requestTaskReport(&Server{m: m}, task.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"尚未记录结构化目标", "此任务已关闭资产覆盖度统计", "- 资产：未统计"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("missing %q:\n%s", want, rec.Body.String())
		}
	}
	if strings.Contains(rec.Body.String(), "关联资产：**0**") {
		t.Fatal("disabled coverage was reported as a measured zero")
	}
}

func TestTaskReportDatabaseErrorDoesNotRenderSuccess(t *testing.T) {
	m := newTaskReportManager(t)
	task := newTaskReportTask(t, m, "failed report", db.TaskCreateOptions{})
	if err := m.pg.Close(); err != nil {
		t.Fatal(err)
	}
	rec := requestTaskReport(&Server{m: m}, task.ID)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "渗透测试报告") {
		t.Fatalf("database failure became a successful report: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTaskReportUnknownTaskDoesNotFallBack(t *testing.T) {
	s := &Server{m: &Manager{active: "known", tasks: map[string]*Task{"known": {ID: "known"}}}}
	rec := requestTaskReport(s, "missing")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing task status = %d", rec.Code)
	}
}

func TestTaskReportNodePaginationHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var store *db.ExplorationStore
	if _, _, err := store.TaskReportNodes(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation = %v", err)
	}
}

func TestTaskReportLimitsAbortBeforeRendering(t *testing.T) {
	m := newTaskReportManager(t)
	t.Run("combined node budget", func(t *testing.T) {
		task := newTaskReportTask(t, m, "oversized record count", db.TaskCreateOptions{})
		if _, err := m.pg.Exec(`INSERT INTO exploration_nodes(exploration_id,kind,payload,state)
SELECT $1, CASE WHEN i%2=0 THEN 'finding' ELSE 'goal' END, '{"text":"row budget fixture"}',
       CASE WHEN i%2=0 THEN 'confirmed' ELSE 'open' END
FROM generate_series(1,$2) AS i`, task.ExpID, db.TaskReportMaxNodes+1); err != nil {
			t.Fatal(err)
		}
		rec := requestTaskReport(&Server{m: m}, task.ID)
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "100000") || strings.Contains(rec.Body.String(), "# 渗透测试报告") {
			t.Fatalf("oversized node count was not explicitly rejected: %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("combined payload budget", func(t *testing.T) {
		task := newTaskReportTask(t, m, "oversized payload", db.TaskCreateOptions{})
		// Each node fits on its own. Together their JSON text exceeds 64 MiB;
		// the preflight must reject before fetching either large payload to Go.
		if _, err := m.pg.Exec(`INSERT INTO exploration_nodes(exploration_id,kind,payload,state)
SELECT $1, kind, jsonb_build_object('text',repeat('x',$2)),
       CASE WHEN kind='finding' THEN 'confirmed' ELSE 'open' END
FROM (VALUES ('goal'),('finding')) AS kinds(kind)`, task.ExpID, db.TaskReportMaxPayloadBytes/2); err != nil {
			t.Fatal(err)
		}
		rec := requestTaskReport(&Server{m: m}, task.ID)
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "64 MiB") || strings.Contains(rec.Body.String(), "# 渗透测试报告") {
			t.Fatalf("oversized payload was not explicitly rejected: %d %s", rec.Code, rec.Body.String())
		}
	})
}
