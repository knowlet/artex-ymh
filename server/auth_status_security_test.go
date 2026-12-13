package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuthStatusFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name            string
		configure       func(*memKV)
		noStore         bool
		wantStatus      int
		wantInitialized bool
	}{
		{name: "uninitialized", wantStatus: http.StatusOK},
		{name: "initialized", configure: func(k *memKV) {
			k.m[authPassKey] = "synthetic-hash"
		}, wantStatus: http.StatusOK, wantInitialized: true},
		{name: "read failure", configure: func(k *memKV) {
			k.err = errTest
		}, wantStatus: http.StatusServiceUnavailable},
		{name: "missing store", noStore: true, wantStatus: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{}
			if !tc.noStore {
				kv := newMemKV()
				if tc.configure != nil {
					tc.configure(kv)
				}
				s.authkv = kv
			}
			w := httptest.NewRecorder()
			s.authStatus(w, httptest.NewRequest(http.MethodGet, "/api/auth/status", nil))
			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, tc.wantStatus)
			}
			var body map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tc.wantStatus != http.StatusOK {
				if _, ok := body["initialized"]; ok {
					t.Fatal("unavailable storage must not report an initialization state")
				}
				return
			}
			if got := body["initialized"]; got != tc.wantInitialized {
				t.Fatalf("initialized = %v, want %v", got, tc.wantInitialized)
			}
		})
	}
}
