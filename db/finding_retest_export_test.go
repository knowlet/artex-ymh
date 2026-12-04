package db

import (
	"context"
	"errors"
	"testing"
)

func TestFindingRetestExportSelectionAndPrivacy(t *testing.T) {
	d, fid := retestDB(t)
	other, err := d.AddFinding(0, 0, "other-retest-export", "other", "low", "", "", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.DeleteFinding(other) })
	for _, id := range []int64{fid, fid, other} {
		if _, err := d.Exec(`INSERT INTO finding_retests(finding_id,status,verdict,snapshot,notes,summary,evidence,error)
			VALUES ($1,'completed','fixed','{"secret":"original-agent-context"}','operator note','saved summary','saved evidence','runtime-secret')`, id); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.ListFindingRetestsForExport(t.Context(), []int64{fid, fid})
	if err != nil || len(got) != 1 || len(got[fid]) != 2 || got[fid][0].ID <= got[fid][1].ID {
		t.Fatalf("history=%+v err=%v", got, err)
	}
	for _, row := range got[fid] {
		if row.Snapshot != nil || row.ConversationID != nil || row.Error != "" || row.Notes != "operator note" || row.Evidence != "saved evidence" {
			t.Fatalf("wrong export projection: %+v", row)
		}
	}
	if empty, err := d.ListFindingRetestsForExport(t.Context(), nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty selection exported history: %+v %v", empty, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.ListFindingRetestsForExport(ctx, []int64{fid}); err == nil {
		t.Fatal("canceled read silently returned incomplete history")
	}
}

func TestFindingRetestExportLimits(t *testing.T) {
	d, fid := retestDB(t)
	if _, err := d.Exec(`INSERT INTO finding_retests(finding_id,status,snapshot)
		SELECT $1,'completed','{}' FROM generate_series(1,$2)`, fid, FindingRetestExportMaxRows+1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ListFindingRetestsForExport(t.Context(), []int64{fid}); !errors.Is(err, ErrFindingRetestExportTooLarge) {
		t.Fatalf("row limit not enforced: %v", err)
	}
	if _, err := d.Exec(`DELETE FROM finding_retests WHERE finding_id=$1`, fid); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO finding_retests(finding_id,status,snapshot,evidence)
		VALUES ($1,'completed','{}',repeat('x',$2))`, fid, FindingRetestExportMaxBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ListFindingRetestsForExport(t.Context(), []int64{fid}); !errors.Is(err, ErrFindingRetestExportTooLarge) {
		t.Fatalf("byte limit not enforced: %v", err)
	}
	ids := make([]int64, FindingRetestExportMaxFindings+1)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	if _, err := d.ListFindingRetestsForExport(t.Context(), ids); !errors.Is(err, ErrFindingRetestExportTooLarge) {
		t.Fatalf("selection limit not enforced: %v", err)
	}
}
