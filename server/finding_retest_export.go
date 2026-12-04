package server

import (
	"context"
	"time"

	"github.com/Autumn-27/artex/db"
)

func (s *Server) findingRetestsForExport(ctx context.Context, findings []*db.DBFinding) (map[int64][]*db.FindingRetest, error) {
	ids := make([]int64, 0, len(findings))
	for _, f := range findings {
		ids = append(ids, f.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return s.m.pg.ListFindingRetestsForExport(ctx, ids)
}
