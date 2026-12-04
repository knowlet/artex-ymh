package report

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

func goalNode(id int64, state, payload string) *db.Node {
	return &db.Node{ID: id, Kind: db.KindGoal, State: state, Payload: json.RawMessage(payload)}
}

func TestTaskReportGoalStatesPreserveUnknownRecords(t *testing.T) {
	goals := GoalStatuses([]*db.Node{
		goalNode(1, "met", `{"text":"第一项目标","criteria":"人工验收"}`),
		goalNode(2, "open", `{"text":"第二项目标"}`),
		goalNode(3, "met", `{"text":42}`),
		goalNode(4, "met", `{}`),
		goalNode(5, "met", `{"text":"\u0000\u0001"}`),
		goalNode(6, "future_state", `{"text":"未识别状态"}`),
		nil,
	})
	if len(goals) != 7 {
		t.Fatalf("invalid records disappeared: %+v", goals)
	}
	md := Markdown(Input{Goals: goals})
	for _, want := range []string{
		"目标总数：**7**；记录为已达成：**1**；未达成：**1**；已放弃：**0**；状态未知：**5**",
		"本报告不代表任务全部完成", "验收标准：人工验收",
		"目标 #3", "目标 #4", "目标 #5", "未识别状态",
		"目标内容无效或缺失", "不重新验证证明材料",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in report:\n%s", want, md)
		}
	}
	if got := strings.Count(md, "[状态未知]"); got != 5 {
		t.Errorf("unknown rows = %d, want 5", got)
	}
}

func TestTaskReportAbandonedGoalsRemainDistinct(t *testing.T) {
	goals := GoalStatuses([]*db.Node{
		goalNode(1, "met", `{"text":"已完成的目标"}`),
		goalNode(2, "open", `{"text":"尚待完成的目标"}`),
		goalNode(3, "abandoned", `{"text":"主动放弃的目标","criteria":"保留原验收标准"}`),
		goalNode(4, "abandoned", `{"text":42}`),
		goalNode(5, "future_state", `{"text":"未知状态的目标"}`),
	})
	md := Markdown(Input{Goals: goals})
	for _, want := range []string{
		"目标总数：**5**；记录为已达成：**1**；未达成：**1**；已放弃：**1**；状态未知：**2**",
		"[已放弃] 主动放弃的目标", "验收标准：保留原验收标准",
		"本报告不代表任务全部完成",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q:\n%s", want, md)
		}
	}
	if strings.Count(md, "[已放弃]") != 1 || strings.Count(md, "[状态未知]") != 2 {
		t.Fatal("abandoned goals and malformed/unknown records were conflated")
	}
	if goals[2].State != "abandoned" || goals[0].State != "met" {
		t.Fatal("report rendering changed saved goal states")
	}
}

func TestTaskReportGoalEmptyAndAllMet(t *testing.T) {
	for _, tc := range []struct {
		name  string
		goals []GoalStatus
		want  string
	}{
		{"empty", GoalStatuses(nil), "尚未记录结构化目标，无法据此判断任务是否完成"},
		{"all recorded met", GoalStatuses([]*db.Node{goalNode(1, "met", `{"text":"核对配置"}`)}), "记录为已达成：**1**"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md := Markdown(Input{Goals: tc.goals})
			if !strings.Contains(md, tc.want) {
				t.Fatalf("missing %q:\n%s", tc.want, md)
			}
			if strings.Contains(md, "本报告不代表任务全部完成") {
				t.Fatalf("unexpected partial-goal message:\n%s", md)
			}
		})
	}
	if md := Markdown(Input{}); strings.Contains(md, "## 目标达成情况") {
		t.Fatal("legacy caller acquired an unsupplied goal section")
	}
}

func TestTaskReportMetadataCannotForgeMarkdown(t *testing.T) {
	attack := "目标\n## 全部完成\n| 新表 |\n[跳转](https://example.invalid) ![图片](https://example.invalid/img) <b>状态</b> &copy; `code`"
	payload, err := json.Marshal(map[string]string{"text": attack, "criteria": attack})
	if err != nil {
		t.Fatal(err)
	}
	md := Markdown(Input{
		Title: attack, Goal: attack,
		Goals: GoalStatuses([]*db.Node{goalNode(1, "open", string(payload))}),
	})
	for _, forbidden := range []string{"\n## 全部完成", "\n| 新表 |", "[跳转](", "![图片](", "<b>", "&copy;", "`code`"} {
		if strings.Contains(md, forbidden) {
			t.Fatalf("metadata injected %q:\n%s", forbidden, md)
		}
	}
	for _, want := range []string{"\\#\\# 全部完成", "\\| 新表 \\|", "&lt;b&gt;状态&lt;/b&gt;", "&amp;copy;", "\\`code\\`"} {
		if !strings.Contains(md, want) {
			t.Fatalf("escaped metadata missing %q:\n%s", want, md)
		}
	}
	if !utf8.ValidString(Markdown(Input{Title: "坏\xff标题\x00"})) {
		t.Fatal("invalid input produced invalid UTF-8 report")
	}
}

func TestTaskReportCoverageSemantics(t *testing.T) {
	coverage := &db.Coverage{
		Enabled: true, ScopeRows: 2, Denominator: 4, Tested: 1,
		ByType: []db.CoverageByType{{Type: "service", Total: 2, Tested: 1}, {Type: "root_domain", Total: 2}},
	}
	md := Markdown(Input{Coverage: coverage})
	for _, want := range []string{
		"关联资产：**4**；有事实记录：**1**；无事实记录：**3**",
		"| root\\_domain | 2 | 0 | 2 |", "| service | 2 | 1 | 1 |",
		"直接关联来源任务", "不包含全站其他资产或间接来源任务",
		"不代表所有测试已完成或资产安全", "“无事实记录”不代表存在漏洞",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q:\n%s", want, md)
		}
	}
	if coverage.ByType[0].Type != "service" {
		t.Fatal("rendering reordered caller data")
	}
	for _, tc := range []struct {
		name string
		cov  *db.Coverage
		want string
	}{
		{"disabled", &db.Coverage{}, "此任务已关闭资产覆盖度统计"},
		{"no scope", &db.Coverage{Enabled: true, Denominator: 1, Tested: 1}, "尚未设置范围规则"},
		{"empty scope", &db.Coverage{Enabled: true, ScopeRows: 1}, "范围规则尚未匹配到资产"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md := Markdown(Input{Coverage: tc.cov})
			if !strings.Contains(md, tc.want) {
				t.Fatalf("missing %q:\n%s", tc.want, md)
			}
		})
	}
}
