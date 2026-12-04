package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
)

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	findings, goals, err := t.Store.TaskReportNodes(r.Context())
	if err != nil {
		if errors.Is(err, db.ErrTaskReportTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, err.Error())
		} else {
			writeErr(w, http.StatusInternalServerError, "读取任务报告数据失败")
		}
		return
	}
	counts := make(map[string]int)
	coverage := &db.Coverage{Enabled: t.CoverageEnabled}
	if t.CoverageEnabled {
		taskID, err := parseTaskID(t.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "任务记录无效")
			return
		}
		coverage, err = s.m.Assets().TaskCoverageWithSources(taskID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "读取报告资产覆盖记录失败")
			return
		}
		coverage.Enabled = true
		for _, row := range coverage.ByType {
			counts[row.Type] = row.Total
		}
	}
	md := report.Markdown(report.Input{
		Title: t.Description, Goal: t.Goal, GeneratedAt: time.Now(),
		AssetCounts: counts, Findings: findings,
		Goals: report.GoalStatuses(goals), Coverage: coverage,
	})
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(md))
}
