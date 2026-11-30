package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Autumn-27/artex/db"
)

func (s *Server) interceptGetAdvisoryModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pg := s.pg(w)
	if pg == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	cfg, err := pg.ReadAdvisoryModelConfig(ctx)
	if err != nil {
		writeErr(w, 503, "無法讀取審查模型設定")
		return
	}
	writeJSON(w, 200, cfg)
}

func (s *Server) interceptSetAdvisoryModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req db.AdvisoryModelUpdate
	if !decodeBoundedJSON(w, r, &req, 16<<10) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	cfg, err := pg.SaveAdvisoryModelConfig(ctx, req)
	if err != nil {
		switch {
		case errors.Is(err, db.ErrAdvisoryModelKeyRequired):
			writeErr(w, 400, "使用 System One 前請填寫 API key")
		case errors.Is(err, db.ErrAdvisoryModelEndpointKey):
			writeErr(w, 400, "變更端點時請重新填寫對應的 API key，或切回裁判模型並清除金鑰")
		case errors.Is(err, db.ErrAdvisoryModelInvalid):
			writeErr(w, 400, "審查模型設定無效；請檢查模型名稱與 HTTPS 端點（本機回環允許 HTTP）")
		default:
			writeErr(w, 503, "無法保存審查模型設定")
		}
		return
	}
	writeJSON(w, 200, cfg)
}
