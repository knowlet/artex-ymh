package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const (
	FindingRetestExportMaxFindings = 10000
	FindingRetestExportMaxRows     = 2000
	FindingRetestExportMaxBytes    = 16 << 20
)

var ErrFindingRetestExportTooLarge = errors.New("复测历史超出导出上限，请缩小所选漏洞范围（最多 10000 个漏洞、2000 条复测记录、16 MiB 复测文字）")

// ListFindingRetestsForExport loads history for exactly the selected findings.
// Two batched reads share a snapshot: the size check cannot race a new result.
// Runtime errors, conversation IDs and the original agent snapshot are omitted.
func (d *DB) ListFindingRetestsForExport(ctx context.Context, findingIDs []int64) (map[int64][]*FindingRetest, error) {
	out := make(map[int64][]*FindingRetest)
	if len(findingIDs) == 0 {
		return out, nil
	}
	seen := make(map[int64]bool)
	ids := make([]int64, 0, min(len(findingIDs), FindingRetestExportMaxFindings))
	for _, id := range findingIDs {
		if id <= 0 {
			return nil, errors.New("invalid finding ID for retest export")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
			if len(ids) > FindingRetestExportMaxFindings {
				return nil, ErrFindingRetestExportTooLarge
			}
		}
	}
	tx, err := d.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var count, textBytes int64
	err = tx.QueryRowContext(ctx, `SELECT count(*), COALESCE(sum(
		octet_length(notes)::bigint + octet_length(summary)::bigint + octet_length(evidence)::bigint), 0)
		FROM finding_retests WHERE finding_id = ANY($1::bigint[])`, ids).Scan(&count, &textBytes)
	if err != nil {
		return nil, fmt.Errorf("count retest export: %w", err)
	}
	if count > FindingRetestExportMaxRows || textBytes > FindingRetestExportMaxBytes {
		return nil, ErrFindingRetestExportTooLarge
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, finding_id, NULL, status, verdict, notes,
		summary, evidence, '', created_at, started_at, finished_at
		FROM finding_retests WHERE finding_id = ANY($1::bigint[]) ORDER BY finding_id, id DESC`, ids)
	if err != nil {
		return nil, fmt.Errorf("read retest export: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRetest(rows)
		if err != nil {
			return nil, err
		}
		out[r.FindingID] = append(out[r.FindingID], r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}
