package db

import (
	"context"
	"database/sql"
	"errors"
)

const (
	TaskReportMaxNodes        = 100000
	TaskReportMaxPayloadBytes = 64 << 20
)

var ErrTaskReportTooLarge = errors.New("任务报告超出上限（目标与漏洞合计最多 100000 条记录、64 MiB JSON 内容），导出已取消")

// TaskReportNodes reads only the columns used by the task report. The combined
// goal/finding budget is checked before any payload reaches the application.
// Keyset pages share that read-only snapshot, so concurrent inserts or payload
// edits cannot invalidate the size check or silently omit an older open goal.
func (s *ExplorationStore) TaskReportNodes(ctx context.Context) (findings, goals []*Node, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	var count, payloadBytes int64
	// One extra row is enough to reject overlarge tasks. For admissible tasks
	// this includes every goal/finding; unrelated graph node kinds do not count.
	err = tx.QueryRowContext(ctx, `SELECT count(*), COALESCE(sum(octet_length(payload::text)::bigint),0)
FROM (SELECT payload FROM exploration_nodes
      WHERE exploration_id=$1 AND kind IN ('finding','goal') LIMIT $2) AS selected`, s.expID, TaskReportMaxNodes+1).Scan(&count, &payloadBytes)
	if err != nil {
		return nil, nil, err
	}
	if count > TaskReportMaxNodes || payloadBytes > TaskReportMaxPayloadBytes {
		return nil, nil, ErrTaskReportTooLarge
	}
	var before int64
	const pageSize = 500
	for {
		rows, err := tx.QueryContext(ctx, `SELECT id,kind,payload,state FROM exploration_nodes
WHERE exploration_id=$1 AND kind IN ('finding','goal') AND ($2::bigint=0 OR id<$2)
ORDER BY id DESC LIMIT $3`, s.expID, before, pageSize)
		if err != nil {
			return nil, nil, err
		}
		pageCount := 0
		for rows.Next() {
			n := &Node{}
			var payload []byte
			if err := rows.Scan(&n.ID, &n.Kind, &payload, &n.State); err != nil {
				rows.Close()
				return nil, nil, err
			}
			n.Payload = payload
			if n.Kind == KindFinding {
				findings = append(findings, n)
			} else {
				goals = append(goals, n)
			}
			before = n.ID
			pageCount++
		}
		err = rows.Err()
		closeErr := rows.Close()
		if err != nil {
			return nil, nil, err
		}
		if closeErr != nil {
			return nil, nil, closeErr
		}
		if pageCount < pageSize {
			break
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return findings, goals, nil
}
