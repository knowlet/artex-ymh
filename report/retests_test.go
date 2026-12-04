package report

import (
	"encoding/json"
	"path"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

func TestFindingRetestExportConclusions(t *testing.T) {
	for _, tc := range []struct{ status, verdict, want string }{
		{"completed", "fixed", "已修复"},
		{"completed", "reproduced", "仍可复现"},
		{"completed", "inconclusive", "无法确认"},
		{"completed", "", "未记录有效结论"},
		{"pending", "fixed", "未完成（无最终结论）"},
		{"running", "fixed", "未完成（无最终结论）"},
		{"failed", "fixed", "未完成（无最终结论）"},
		{"stopped", "fixed", "未完成（无最终结论）"},
	} {
		t.Run(tc.status+"_"+tc.verdict, func(t *testing.T) {
			out := FindingRetestsMarkdown([]*db.FindingRetest{{ID: 1, Status: tc.status, Verdict: tc.verdict, Summary: "saved summary", Evidence: "saved evidence"}})
			if !strings.Contains(out, "**结论**："+tc.want+"\n") {
				t.Fatalf("wrong conclusion: %s", out)
			}
			if tc.status != "completed" && (!strings.Contains(out, "过程证据（未构成最终结论）") || strings.Contains(out, "**结论**：已修复")) {
				t.Fatalf("unfinished run promoted to verified result: %s", out)
			}
		})
	}
}

func TestFindingRetestExportScopePrivacyAndLiteralEvidence(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.FixedZone("Taipei", 8*3600))
	convID := int64(987654321)
	rows := []*db.FindingRetest{
		{ID: 1, FindingID: 42, Status: "completed", Verdict: "reproduced", CreatedAt: now, Notes: "v2 staging only", Summary: "older summary", Evidence: "older proof"},
		{ID: 2, FindingID: 42, Status: "completed", Verdict: "fixed", CreatedAt: now, StartedAt: &now, FinishedAt: &now, Evidence: "response\n```\n<script>sample()</script>\n````\nend",
			Snapshot: json.RawMessage(`{"private":"snapshot-secret"}`), Error: "runtime-secret", ConversationID: &convID},
		{ID: 3, FindingID: 99, Status: "completed", Verdict: "fixed", Summary: "unselected-secret"},
	}
	f := &db.DBFinding{ID: 42, Name: "fixture", Status: "pending"}
	history := map[int64][]*db.FindingRetest{42: rows, 99: rows[2:]}
	for _, out := range []string{FindingsMarkdown([]*db.DBFinding{f}, now, history), SingleFindingMarkdown(f, now, history)} {
		for _, want := range []string{"共 2 次", "2026-12-05T02:00:00Z", "开始时间", "结束时间", "v2 staging only", "older proof", "`````text\nresponse\n```\n<script>sample()</script>\n````\nend\n`````"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in %s", want, out)
			}
		}
		for _, secret := range []string{"snapshot-secret", "runtime-secret", "987654321", "unselected-secret"} {
			if strings.Contains(out, secret) {
				t.Fatalf("unexported data leaked: %q", secret)
			}
		}
		if strings.Index(out, "复测 #2") > strings.Index(out, "复测 #1") {
			t.Fatal("retests not sorted newest first")
		}
	}
	if rows[0].ID != 1 {
		t.Fatal("renderer mutated caller's history ordering")
	}
	if out := SingleFindingMarkdown(f, now, map[int64][]*db.FindingRetest{}); !strings.Contains(out, "尚无复测记录") {
		t.Fatal("missing explicit no-history state")
	}
	if out := SingleFindingMarkdown(f, now); strings.Contains(out, "复测记录") {
		t.Fatal("legacy caller without loaded history claims it has checked history")
	}
}

func TestFindingFilenameRetainsValidUTF8(t *testing.T) {
	for _, title := range []string{strings.Repeat("證", 80), strings.Repeat("𠀀", 80), "../../" + strings.Repeat("漏洞/證據", 50)} {
		name := FindingFilename(&db.DBFinding{ID: 12, Severity: "high", Name: title})
		if !utf8.ValidString(name) || len(name) > 124 || !strings.HasSuffix(name, ".md") || name != path.Base(name) || strings.ContainsAny(name, "/\\") {
			t.Fatalf("invalid exported filename %q (%d bytes)", name, len(name))
		}
	}
}

func TestFindingRetestExportCombinesHistories(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	f := &db.DBFinding{ID: 42, Name: "selected finding", Severity: "low"}
	histories := []map[int64][]*db.FindingRetest{
		nil,
		{42: {{ID: 101, FindingID: 42, Status: "completed", Verdict: "reproduced", Notes: "first batch", CreatedAt: now}}},
		{
			42: {
				nil,
				{ID: 202, FindingID: 42, Status: "completed", Verdict: "fixed", Notes: "second batch", CreatedAt: now},
				{ID: 303, FindingID: 99, Notes: "mismatched finding must not appear"},
			},
			99: {{ID: 404, FindingID: 99, Notes: "unselected finding must not appear"}},
		},
	}
	for _, out := range []string{FindingsMarkdown([]*db.DBFinding{f}, now, histories...), SingleFindingMarkdown(f, now, histories...)} {
		for _, want := range []string{"共 2 次", "first batch", "second batch", "复测 #101", "复测 #202"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing history %q:\n%s", want, out)
			}
		}
		for _, forbidden := range []string{"mismatched finding must not appear", "unselected finding must not appear"} {
			if strings.Contains(out, forbidden) {
				t.Fatalf("history escaped the selected finding: %q", forbidden)
			}
		}
		if strings.Index(out, "复测 #202") > strings.Index(out, "复测 #101") {
			t.Fatal("combined histories not sorted newest first")
		}
	}
}

func TestFindingExportSectionHeadingHierarchy(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	findings := []*db.DBFinding{
		{ID: 1, Name: "first", Severity: "low", TrafficBindings: []db.FindingTrafficBinding{{ID: 11}}},
		{ID: 2, Name: "second", Severity: "low", TrafficBindings: []db.FindingTrafficBinding{{ID: 22}}},
	}
	history := map[int64][]*db.FindingRetest{
		1: {{ID: 101, FindingID: 1, Status: "completed", Verdict: "fixed", CreatedAt: now}},
		2: {{ID: 202, FindingID: 2, Status: "completed", Verdict: "reproduced", CreatedAt: now}},
	}
	aggregate := FindingsMarkdown(findings, now, history)
	for _, want := range []string{"\n#### 关联流量证据\n", "\n#### 复测记录\n", "\n##### 复测 #"} {
		if got := strings.Count(aggregate, want); got != 2 {
			t.Errorf("aggregate count of %q = %d, want 2:\n%s", want, got, aggregate)
		}
	}
	for _, forbidden := range []string{"\n## 关联流量证据\n", "\n## 复测记录\n", "\n### 复测 #"} {
		if strings.Contains(aggregate, forbidden) {
			t.Errorf("section escapes its finding heading: %q", forbidden)
		}
	}
	second := strings.Index(aggregate, "### 2. [LOW] second")
	if second < 0 || strings.Index(aggregate, "##### 复测 #101") > second || strings.Index(aggregate, "##### 复测 #202") < second {
		t.Fatal("retest sections moved across finding boundaries")
	}
	single := SingleFindingMarkdown(findings[0], now, history)
	for _, want := range []string{"\n## 关联流量证据\n", "\n## 复测记录\n", "\n### 复测 #101\n"} {
		if !strings.Contains(single, want) {
			t.Errorf("standalone report missing %q:\n%s", want, single)
		}
	}
}
