package server

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

func TestFindingRetestHistoryInMarkdownAndZipExports(t *testing.T) {
	s, f, request := trafficEvidenceServer(t)
	other, err := s.m.pg.AddFinding(0, 0, "unselected", "other", "low", "", "", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.m.pg.DeleteFinding(other) })
	for _, id := range []int64{f.FindingID, other} {
		note := "selected operator note"
		if id == other {
			note = "unselected history must not appear"
		}
		if _, err := s.m.pg.Exec(`INSERT INTO finding_retests(finding_id,status,verdict,snapshot,notes,summary,evidence,error,started_at,finished_at)
			VALUES ($1,'completed','fixed','{"secret":"agent-snapshot-secret"}',$2,'verified result','stored retest evidence','runtime-secret',now(),now())`, id, note); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.m.pg.Exec(`INSERT INTO finding_retests(finding_id,status,verdict,snapshot,summary,evidence)
		VALUES ($1,'failed','fixed','{}','unfinished summary','unfinished proof')`, f.FindingID); err != nil {
		t.Fatal(err)
	}
	title := strings.Repeat("證據", 100)
	if _, err := s.m.pg.Exec(`UPDATE findings SET name=$2 WHERE id=$1`, f.FindingID, title); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"md-single", "md-zip"} {
		w := request(http.MethodGet, fmt.Sprintf("/api/exploration/findings/export?scope=selected&ids=%d&format=%s", f.FindingID, format), "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", format, w.Code, w.Body)
		}
		out := w.Body.String()
		if format == "md-zip" {
			archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
			if err != nil || len(archive.File) != 1 {
				t.Fatalf("archive=%+v err=%v", archive, err)
			}
			entry := archive.File[0]
			if !utf8.ValidString(entry.Name) || !strings.HasSuffix(entry.Name, ".md") {
				t.Fatal("invalid UTF-8 filename", entry.Name)
			}
			if !strings.Contains(entry.Name, "證據") {
				t.Fatal("Chinese finding title missing from filename", entry.Name)
			}
			r, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			out = string(raw)
		}
		for _, want := range []string{title, "共 2 次", "selected operator note", "stored retest evidence", "**结论**：已修复", "**执行状态**：执行失败", "**结论**：未完成（无最终结论）"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s missing %q: %s", format, want, out)
			}
		}
		for _, secret := range []string{"unselected history must not appear", "agent-snapshot-secret", "runtime-secret"} {
			if strings.Contains(out, secret) {
				t.Fatalf("%s leaked %q", format, secret)
			}
		}
		if strings.Count(out, "**结论**：已修复") != 1 {
			t.Fatal("failed staged verdict promoted to completed result")
		}
	}
}

func TestFindingRetestExportReadFailureAndLimitsAbortDownload(t *testing.T) {
	s, f, request := trafficEvidenceServer(t)
	url := fmt.Sprintf("/api/exploration/findings/export?scope=selected&ids=%d&format=md-single", f.FindingID)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequest(http.MethodGet, url, nil).WithContext(ctx)
	w := httptest.NewRecorder()
	s.findingsExport(w, r)
	if w.Code != http.StatusInternalServerError || w.Header().Get("Content-Disposition") != "" || !strings.Contains(w.Body.String(), "无法读取复测历史") {
		t.Fatalf("failed history read became incomplete download: %d %s", w.Code, w.Body)
	}
	if _, err := s.m.pg.Exec(`INSERT INTO finding_retests(finding_id,status,snapshot)
		SELECT $1,'completed','{}' FROM generate_series(1,$2)`, f.FindingID, db.FindingRetestExportMaxRows+1); err != nil {
		t.Fatal(err)
	}
	w = request(http.MethodGet, url, "")
	if w.Code != http.StatusRequestEntityTooLarge || w.Header().Get("Content-Disposition") != "" || !strings.Contains(w.Body.String(), "缩小") {
		t.Fatalf("oversized history became truncated download: %d %s", w.Code, w.Body)
	}
}
