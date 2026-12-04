package report

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
)

// FindingRetestsMarkdown renders saved history without interpreting an unfinished
// run's staged verdict as a completed verification. It never exports the agent
// snapshot, conversation log, conversation ID or runtime error detail.
func FindingRetestsMarkdown(rows []*db.FindingRetest) string {
	return findingRetestsMarkdown(rows, 2)
}

func findingRetestsMarkdown(rows []*db.FindingRetest, headingLevel int) string {
	items := make([]*db.FindingRetest, 0, len(rows))
	for _, row := range rows {
		if row != nil {
			items = append(items, row)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].ID > items[j].ID })
	var b strings.Builder
	heading := strings.Repeat("#", headingLevel)
	fmt.Fprintf(&b, "\n%s 复测记录\n\n", heading)
	if len(items) == 0 {
		b.WriteString("尚无复测记录；漏洞处置状态不等同于复测结论。\n\n")
		return b.String()
	}
	fmt.Fprintf(&b, "共 %d 次，最新记录在前。执行未完成时，已保存的过程记录不构成最终结论。\n\n", len(items))
	for _, r := range items {
		fmt.Fprintf(&b, "%s# 复测 #%d\n\n", heading, r.ID)
		fmt.Fprintf(&b, "- **执行状态**：%s\n", retestExecutionLabel(r.Status))
		fmt.Fprintf(&b, "- **结论**：%s\n", retestConclusion(r.Status, r.Verdict))
		fmt.Fprintf(&b, "- **创建时间**：%s\n", retestTime(r.CreatedAt))
		if r.StartedAt != nil {
			fmt.Fprintf(&b, "- **开始时间**：%s\n", retestTime(*r.StartedAt))
		}
		if r.FinishedAt != nil {
			fmt.Fprintf(&b, "- **结束时间**：%s\n", retestTime(*r.FinishedAt))
		}
		b.WriteString("\n")
		writeRetestText(&b, "操作人员补充说明", r.Notes)
		summaryLabel, evidenceLabel := "结论摘要", "复测证据"
		if r.Status != "completed" {
			summaryLabel, evidenceLabel = "过程摘要（未构成最终结论）", "过程证据（未构成最终结论）"
		}
		writeRetestText(&b, summaryLabel, r.Summary)
		writeRetestText(&b, evidenceLabel, r.Evidence)
	}
	return b.String()
}

func retestExecutionLabel(status string) string {
	switch status {
	case "pending":
		return "待执行"
	case "running":
		return "执行中"
	case "completed":
		return "已完成"
	case "failed":
		return "执行失败"
	case "stopped":
		return "已停止"
	default:
		return "未知状态"
	}
}

func retestConclusion(status, verdict string) string {
	if status != "completed" {
		return "未完成（无最终结论）"
	}
	switch verdict {
	case "fixed":
		return "已修复"
	case "reproduced":
		return "仍可复现"
	case "inconclusive":
		return "无法确认"
	default:
		return "未记录有效结论"
	}
}

func retestTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func writeRetestText(b *strings.Builder, label, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	// A saved response may contain Markdown or a closing fence. Preserve it as
	// literal evidence with a delimiter longer than every contained backtick run.
	longest, run := 2, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	fmt.Fprintf(b, "**%s：**\n\n%stext\n%s\n%s\n\n", label, fence, text, fence)
}

func findingRetestMarkdown(id int64, histories []map[int64][]*db.FindingRetest, headingLevel int) string {
	if len(histories) == 0 {
		return ""
	}
	var rows []*db.FindingRetest
	// Each optional history contributes its matching rows; callers may load
	// history in separate batches. Keep the finding boundary for every batch.
	for _, history := range histories {
		for _, row := range history[id] {
			if row != nil && row.FindingID == id {
				rows = append(rows, row)
			}
		}
	}
	return findingRetestsMarkdown(rows, headingLevel)
}
