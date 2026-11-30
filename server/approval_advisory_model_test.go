package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/approvalreview"
	"github.com/Autumn-27/artex/db"
)

const systemOneFixtureReply = `{"model":"jev-1.14.0","answers":{"risk":{"type":"choice","choice":"low","probabilities":{"low":0.85,"medium":0.05,"high":0.05,"critical":0.01,"unknown":0.04},"confidence":0.71},"recommendation":{"type":"choice","choice":"consider_approval","probabilities":{"consider_approval":0.8,"consider_denial":0.05,"needs_investigation":0.15},"confidence":0.62}},"usage":{"input_tokens":357,"output_tokens":38}}`

func advisoryModelRequest(h http.Handler, token, method, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/intercept/advisory-model", strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func systemOneAPIConfig(t *testing.T, s *Server, handler http.HandlerFunc) string {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	endpoint := upstream.URL + "/v1/systemone"
	_, err := s.m.pg.SaveAdvisoryModelConfig(t.Context(), db.AdvisoryModelUpdate{
		Provider: "system_one", Endpoint: endpoint, Model: "jev-1.14", APIKey: "fixture-system-one-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	return endpoint
}

func TestApprovalAdvisoryModelSettingsAuthAndSecrets(t *testing.T) {
	p := &advisoryFake{}
	s, h, _, token := advisoryAPIFixture(t, p)
	for _, method := range []string{"GET", "PUT"} {
		if w := advisoryModelRequest(h, "", method, "{}"); w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s: %d", method, w.Code)
		}
	}
	w := advisoryModelRequest(h, token, "GET", "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"provider":"llm"`) {
		t.Fatalf("default settings: %d %s", w.Code, w.Body)
	}
	put := `{"provider":"system_one","endpoint":"https://opencode.ai/inference/go/systemone/v1","model":"jev-1.14","api_key":"fixture-secret-key"}`
	w = advisoryModelRequest(h, token, "PUT", put)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"api_key_set":true`) || strings.Contains(w.Body.String(), "fixture-secret-key") {
		t.Fatalf("save or credential redaction: %d %s", w.Code, w.Body)
	}
	before, err := s.m.pg.ReadAdvisoryModelConfig(t.Context())
	if err != nil || before.Endpoint != approvalreview.DefaultSystemOneEndpoint || before.APIKey != "fixture-secret-key" {
		t.Fatal("configuration was not saved atomically")
	}
	w = advisoryModelRequest(h, token, "GET", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "fixture-secret-key") || strings.Contains(w.Body.String(), `"api_key":`) || strings.Contains(w.Body.String(), before.Version) {
		t.Fatal("GET exposed a credential or internal revision")
	}
	w = advisoryModelRequest(h, token, "PUT", `{"provider":"system_one","endpoint":"https://opencode.ai/inference/systemone/v1/systemone","model":"jev-1.14"}`)
	if w.Code != 400 {
		t.Fatal("stored key was permitted to move to another endpoint", w.Code)
	}
	after, _ := s.m.pg.ReadAdvisoryModelConfig(t.Context())
	if after.Version != before.Version || after.Endpoint != before.Endpoint || after.APIKey != before.APIKey {
		t.Fatal("rejected save partially changed configuration")
	}
	w = advisoryModelRequest(h, token, "PUT", `{"provider":"system_one","model":"gemini-decision-1","api_key":""}`)
	if w.Code != 200 {
		t.Fatal("empty key did not retain existing credential", w.Code, w.Body)
	}
	after, _ = s.m.pg.ReadAdvisoryModelConfig(t.Context())
	if after.APIKey != before.APIKey || after.Version == before.Version {
		t.Fatal("key preservation or revision change failed")
	}
	w = advisoryModelRequest(h, token, "PUT", `{"provider":"system_one","clear_api_key":true}`)
	if w.Code != 400 {
		t.Fatal("enabled incomplete System One configuration")
	}
	w = advisoryModelRequest(h, token, "PUT", `{"provider":"llm","clear_api_key":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"api_key_set":false`) {
		t.Fatal("explicit credential removal failed", w.Code, w.Body)
	}
	if p.calls.Load() != 0 {
		t.Fatal("configuration read/save initiated inference")
	}
}

func TestApprovalAdvisoryModelSettingsRejectInvalid(t *testing.T) {
	s, h, _, token := advisoryAPIFixture(t, &advisoryFake{})
	for _, body := range []string{
		`null`, `{}`, `{"provider":"chat"}`,
		`{"provider":"system_one","endpoint":"http://example.com/v1/systemone","api_key":"k"}`,
		`{"provider":"system_one","endpoint":"https://user:pass@example.com/v1/systemone","api_key":"k"}`,
		`{"provider":"system_one","endpoint":"https://example.com/v1/systemone?key=secret","api_key":"k"}`,
		`{"provider":"system_one","api_key":"key\r\nheader: injected"}`,
		`{"provider":"system_one","model":"bad\nmodel","api_key":"k"}`,
		`{"provider":"llm"} {"provider":"system_one"}`,
	} {
		w := advisoryModelRequest(h, token, "PUT", body)
		if w.Code != 400 {
			t.Fatalf("invalid configuration accepted: status %d", w.Code)
		}
	}
	if w := advisoryModelRequest(h, token, "PUT", `{"provider":"llm","api_key":"`+strings.Repeat("x", 17<<10)+`"}`); w.Code != 413 {
		t.Fatal("oversized configuration accepted", w.Code)
	}
	cfg, err := s.m.pg.ReadAdvisoryModelConfig(t.Context())
	if err != nil || cfg.Provider != "llm" || cfg.APIKeySet || cfg.Version != "default" {
		t.Fatal("invalid request mutated default configuration")
	}
}

func TestApprovalAdvisorySystemOneAPIAndPersistentCache(t *testing.T) {
	p := &advisoryFake{}
	s, h, id, token := advisoryAPIFixture(t, p)
	var initialSource string
	var initiallyUndecided bool
	if err := s.m.pg.QueryRow(`SELECT decision_source,decided_at IS NULL FROM intercept_pending WHERE id=$1`, id).Scan(&initialSource, &initiallyUndecided); err != nil || !initiallyUndecided {
		t.Fatal("invalid pending approval fixture", err)
	}
	var calls atomic.Int32
	systemOneAPIConfig(t, s, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/v1/systemone" || r.Header.Get("Authorization") != "Bearer fixture-system-one-key" ||
			strings.Contains(string(body), "fixture-system-one-key") || strings.Contains(string(body), `"messages"`) || strings.Contains(string(body), `"endpoint"`) {
			t.Error("incorrect or credential-bearing System One request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, systemOneFixtureReply)
	})
	// System One must work without any chat profile, including a stale judge ID.
	if _, err := s.m.pg.Exec(`DELETE FROM llm_profiles`); err != nil {
		t.Fatal(err)
	}
	if w := advisoryRequest(h, id, token, "GET", ""); w.Code != 200 || calls.Load() != 0 {
		t.Fatal("GET initiated a model call")
	}
	for range 2 {
		w := advisoryRequest(h, id, token, "POST", "{}")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"current":true`) || !strings.Contains(w.Body.String(), `"provider":"system_one"`) ||
			!strings.Contains(w.Body.String(), `"model":"jev-1.14.0"`) || strings.Contains(w.Body.String(), "fixture-system-one-key") {
			t.Fatalf("review failed: %d %s", w.Code, w.Body)
		}
	}
	if calls.Load() != 1 || p.calls.Load() != 0 {
		t.Fatal("duplicate call or fallback to chat provider", calls.Load(), p.calls.Load())
	}
	src, err := s.m.pg.ReadApprovalAdvisory(t.Context(), id)
	if err != nil || src.Status != "pending" || src.Advisory.State != "succeeded" || src.Advisory.ProfileID != 0 || src.Advisory.Decision == nil {
		t.Fatal("classification not persisted or approval changed", err)
	}
	decision := src.Advisory.Decision
	if decision.Risk.Probabilities["low"] != 0.85 || decision.Risk.Confidence == nil || *decision.Risk.Confidence != 0.71 {
		t.Fatal("probability and confidence were conflated")
	}
	var untouched bool
	if err := s.m.pg.QueryRow(`SELECT decision_source=$2 AND decided_at IS NULL FROM intercept_pending WHERE id=$1`, id, initialSource).Scan(&untouched); err != nil || !untouched {
		t.Fatal("advisory acquired approval authority")
	}
	if w := advisoryRequest(h, id, token, "GET", ""); w.Code != 200 || calls.Load() != 1 || !strings.Contains(w.Body.String(), `"probabilities"`) {
		t.Fatal("saved classification was not readable without inference")
	}
}

func TestApprovalAdvisorySystemOneKeyRotationInvalidatesInFlight(t *testing.T) {
	s, h, id, token := advisoryAPIFixture(t, &advisoryFake{})
	entered, release := make(chan struct{}), make(chan struct{})
	var enterOnce, releaseOnce sync.Once
	endpoint := systemOneAPIConfig(t, s, func(w http.ResponseWriter, r *http.Request) {
		enterOnce.Do(func() { close(entered) })
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, systemOneFixtureReply)
	})
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- advisoryRequest(h, id, token, "POST", "{}") }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("System One request did not start")
	}
	_, err := s.m.pg.SaveAdvisoryModelConfig(t.Context(), db.AdvisoryModelUpdate{
		Provider: "system_one", Endpoint: endpoint, Model: "jev-1.14", APIKey: "rotated-fixture-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case w := <-done:
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"stale"`) || strings.Contains(w.Body.String(), `"current":true`) {
			t.Fatalf("old credential revision remained current: %d %s", w.Code, w.Body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("review did not finish")
	}
	src, _ := s.m.pg.ReadApprovalAdvisory(t.Context(), id)
	if src.Status != "pending" || src.Advisory.Result != nil || src.Advisory.Decision != nil {
		t.Fatal("stale result or metadata retained as a recommendation")
	}
	if w := advisoryRequest(h, id, token, "POST", "{}"); w.Code != 200 || !strings.Contains(w.Body.String(), `"current":true`) {
		t.Fatal("new revision could not be reviewed", w.Code, w.Body)
	}
}

func TestApprovalAdvisorySystemOneFailureDoesNotFallback(t *testing.T) {
	p := &advisoryFake{}
	s, h, id, token := advisoryAPIFixture(t, p)
	var calls atomic.Int32
	systemOneAPIConfig(t, s, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"fixture-system-one-key provider secret"}`)
	})
	w := advisoryRequest(h, id, token, "POST", "{}")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"failed"`) || strings.Contains(w.Body.String(), "provider secret") || strings.Contains(w.Body.String(), "fixture-system-one-key") {
		t.Fatal("provider error leaked or failed open", w.Code, w.Body)
	}
	src, err := s.m.pg.ReadApprovalAdvisory(t.Context(), id)
	if err != nil || src.Status != "pending" || src.Advisory.Result != nil || src.Advisory.Decision != nil || p.calls.Load() != 0 || calls.Load() != 1 {
		t.Fatal("failure changed approval, retried or selected another model", err)
	}
}

func TestApprovalAdvisorySystemOneAutomaticBudgetAndCache(t *testing.T) {
	p := &advisoryFake{}
	s, _, id, _ := advisoryAPIFixture(t, p)
	var calls atomic.Int32
	systemOneAPIConfig(t, s, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, systemOneFixtureReply)
	})
	if err := s.m.pg.SaveAdvisoryAutoConfig(db.AdvisoryAutoConfig{
		Enabled: true, ConsentAt: time.Now().UTC(), GlobalSlots: 1, MaxRetries: 1, DailyBudget: 2,
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result, err := s.runApprovalAdvisoryReview(t.Context(), id, "auto")
		if err != nil || !result.current || result.src.Advisory.Trigger != "auto" {
			t.Fatal("background review failed", err)
		}
	}
	cfg, err := s.m.pg.ReadAdvisoryAutoConfig(t.Context())
	if err != nil || cfg.DailyUsed != 1 || calls.Load() != 1 || p.calls.Load() != 0 {
		t.Fatal("background review bypassed budget or cache", err)
	}
	src, _ := s.m.pg.ReadApprovalAdvisory(t.Context(), id)
	if src.Status != "pending" || src.Advisory.Decision == nil {
		t.Fatal("automatic review did not retain advisory-only classification")
	}
}

func TestApprovalAdvisoryModelRevisionInvalidatesSavedResult(t *testing.T) {
	s, h, id, token := advisoryAPIFixture(t, &advisoryFake{})
	endpoint := systemOneAPIConfig(t, s, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, systemOneFixtureReply)
	})
	if w := advisoryRequest(h, id, token, "POST", "{}"); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	for _, update := range []db.AdvisoryModelUpdate{
		{Provider: "system_one", Endpoint: endpoint, Model: "gpt-6-luna-decision"},
		{Provider: "llm", Endpoint: endpoint, Model: "gpt-6-luna-decision"},
	} {
		if _, err := s.m.pg.SaveAdvisoryModelConfig(t.Context(), update); err != nil {
			t.Fatal(err)
		}
		w := advisoryRequest(h, id, token, "GET", "")
		var response map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response["current"] != false {
			t.Fatal("provider/model change left cached result current", w.Code, w.Body)
		}
	}
}
