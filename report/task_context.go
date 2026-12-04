package report

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/Autumn-27/artex/db"
)

// GoalStatus is a saved goal record, not an independent verification of its
// evidence. Invalid records remain visible and do not count as completed goals.
type GoalStatus struct {
	ID       int64
	Text     string
	Criteria string
	State    string
	Valid    bool
}

// GoalStatuses preserves one result for every input record. An empty slice is
// deliberately non-nil so a report can distinguish no goals from omitted data.
func GoalStatuses(nodes []*db.Node) []GoalStatus {
	goals := make([]GoalStatus, 0, len(nodes))
	for _, n := range nodes {
		g := GoalStatus{}
		if n != nil {
			g.ID, g.State = n.ID, n.State
			var payload struct {
				Text     string `json:"text"`
				Criteria string `json:"criteria"`
			}
			if n.Kind == db.KindGoal && json.Unmarshal(n.Payload, &payload) == nil && strings.TrimSpace(plainText(payload.Text)) != "" {
				g.Text, g.Criteria, g.Valid = payload.Text, payload.Criteria, true
			}
		}
		goals = append(goals, g)
	}
	return goals
}

func writeGoalStatus(b *strings.Builder, goals []GoalStatus) {
	if goals == nil {
		return
	}
	b.WriteString("## 目标达成情况\n\n")
	if len(goals) == 0 {
		b.WriteString("尚未记录结构化目标，无法据此判断任务是否完成。\n\n")
		return
	}
	var met, open, abandoned, unknown int
	for _, g := range goals {
		switch {
		case g.Valid && g.State == "met":
			met++
		case g.Valid && g.State == "open":
			open++
		case g.Valid && g.State == "abandoned":
			abandoned++
		default:
			unknown++
		}
	}
	fmt.Fprintf(b, "- 目标总数：**%d**；记录为已达成：**%d**；未达成：**%d**；已放弃：**%d**；状态未知：**%d**。\n\n", len(goals), met, open, abandoned, unknown)
	if met != len(goals) {
		b.WriteString("> 目标尚未全部记录为已达成；本报告不代表任务全部完成。\n\n")
	}
	b.WriteString("此处展示已保存的目标状态，不重新验证证明材料，也不改变任务状态。\n\n")
	for i, g := range goals {
		status := "状态未知"
		switch {
		case g.Valid && g.State == "met":
			status = "已记录达成"
		case g.Valid && g.State == "open":
			status = "未达成"
		case g.Valid && g.State == "abandoned":
			status = "已放弃"
		}
		label := g.Text
		if !g.Valid {
			label = "目标内容无效或缺失，请检查原始记录"
		}
		fmt.Fprintf(b, "%d. [%s] %s", i+1, status, plainText(label))
		if g.ID > 0 {
			fmt.Fprintf(b, "（目标 #%d）", g.ID)
		}
		b.WriteByte('\n')
		if g.Valid && strings.TrimSpace(g.Criteria) != "" {
			fmt.Fprintf(b, "   - 验收标准：%s\n", plainText(g.Criteria))
		}
	}
	b.WriteByte('\n')
}

func writeCoverage(b *strings.Builder, coverage *db.Coverage) {
	if coverage == nil {
		return
	}
	b.WriteString("## 资产覆盖说明\n\n")
	if !coverage.Enabled {
		b.WriteString("此任务已关闭资产覆盖度统计，本报告未计算覆盖度。\n\n")
		return
	}
	fmt.Fprintf(b, "- 关联资产：**%d**；有事实记录：**%d**；无事实记录：**%d**。\n\n", coverage.Denominator, coverage.Tested, coverage.Denominator-coverage.Tested)
	b.WriteString("资产集合包含本任务及直接关联来源任务的范围匹配资产与图中锚定资产，不包含全站其他资产或间接来源任务。漏洞明细仍属于本任务。\n\n")
	b.WriteString("“有事实记录”仅表示资产关联了事实节点，不代表所有测试已完成或资产安全；“无事实记录”不代表存在漏洞。\n\n")
	if coverage.ScopeRows == 0 {
		b.WriteString("> 尚未设置范围规则；锚定资产只能说明已有记录，无法据此判断整体授权范围的覆盖程度。\n\n")
	} else if coverage.Denominator == 0 {
		b.WriteString("> 范围规则尚未匹配到资产，无法据此判断覆盖程度。\n\n")
	}
	if len(coverage.ByType) == 0 {
		return
	}
	rows := append([]db.CoverageByType(nil), coverage.ByType...)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Type < rows[j].Type })
	b.WriteString("| 资产类型 | 关联资产 | 有事实记录 | 无事实记录 |\n| --- | ---: | ---: | ---: |\n")
	for _, row := range rows {
		fmt.Fprintf(b, "| %s | %d | %d | %d |\n", plainText(row.Type), row.Total, row.Tested, row.Total-row.Tested)
	}
	b.WriteByte('\n')
}

// plainText keeps metadata on one Markdown line and prevents target-controlled
// text from inserting headings, tables, links, images or forged status sections.
// Finding reports retain their existing Markdown rendering behavior.
func plainText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		case unicode.IsControl(r):
			continue
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case strings.ContainsRune("\\`*_{}[]()#+-.!|~", r):
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
