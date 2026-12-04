package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// MCPHealth describes a completed initialize + tools/list check. Error contains
// only a local diagnostic message, never the remote response or credentials.
type MCPHealth struct {
	CheckedAt time.Time `json:"checked_at"`
	OK        bool      `json:"ok"`
	LatencyMS int64     `json:"latency_ms"`
	ToolCount int       `json:"tool_count"`
	Error     string    `json:"error,omitempty"`
}

// SaveMCPDiscovery publishes the check and, on success, its tool cache atomically.
// A failed check preserves the last successful cache. An edited/deleted server or
// a check that started before a newer completed check cannot publish stale data.
// PostgreSQL stores microseconds: indistinguishable start times retain the first
// published observation instead of allowing a late result to overwrite it.
func (d *DB) SaveMCPDiscovery(ctx context.Context, serverID, revision int64, started time.Time, health MCPHealth, tools []MCPTool) (bool, error) {
	started = started.UTC().Truncate(time.Microsecond)
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var current int64
	var previous sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT config_revision,health_started_at FROM mcp_servers WHERE id=$1 FOR UPDATE`, serverID).Scan(&current, &previous)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if current != revision || (previous.Valid && !started.After(previous.Time)) {
		return false, nil
	}
	if health.OK {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mcp_tools_cache WHERE server_id=$1`, serverID); err != nil {
			return false, err
		}
		for _, tool := range tools {
			if _, err := tx.ExecContext(ctx, `INSERT INTO mcp_tools_cache(server_id,tool_name,description) VALUES ($1,$2,$3)
ON CONFLICT (server_id,tool_name) DO UPDATE SET description=EXCLUDED.description`, serverID, tool.Name, tool.Description); err != nil {
				return false, err
			}
		}
		// Count the committed cache, including providers that return duplicate names.
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM mcp_tools_cache WHERE server_id=$1`, serverID).Scan(&health.ToolCount); err != nil {
			return false, err
		}
		health.Error = ""
	} else {
		health.ToolCount = 0
	}
	raw, err := json.Marshal(health)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mcp_servers SET health=$1,health_started_at=$2 WHERE id=$3`, string(raw), started, serverID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// MCPConfigCurrent admits a queued discovery snapshot immediately before dialing.
// An edit committed before this read rejects the snapshot. Later edits invalidate
// publication, but cannot revoke an already admitted connection or process.
func (d *DB) MCPConfigCurrent(ctx context.Context, serverID, revision int64) (bool, error) {
	var current bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mcp_servers WHERE id=$1 AND config_revision=$2)`, serverID, revision).Scan(&current)
	return current, err
}
