package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	actool "github.com/Autumn-27/norma/tool"
)

func searchString(v string) *string { return &v }
func searchBool(v bool) *bool       { return &v }

func TestWebSearchSettingsRoundTripPG(t *testing.T) {
	s, _ := authSecurityPG(t)
	body := `{"web_search_enabled":true,"web_search_backend":" EXA ","web_search_proxy":"socks5://127.0.0.1:1080","brave_search_api_key":"fixture-brave","tavily_search_api_key":"fixture-tavily","anspire_search_api_key":"fixture-anspire","bocha_search_api_key":"fixture-bocha","exa_search_api_key":" fixture-exa ","firecrawl_search_api_key":"fixture-firecrawl"}`
	w := httptest.NewRecorder()
	s.putSettings(w, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	for name := range webSearchKeys(&agent.WebSearchOpts{}) {
		if _, exposed := response[name]; exposed || strings.Contains(w.Body.String(), "fixture-") {
			t.Fatal("settings response exposed a search secret")
		}
		flag := strings.TrimSuffix(name, "_search_api_key") + "_key_set"
		if response[flag] != true {
			t.Fatalf("missing configured indicator %s", flag)
		}
	}
	if got := s.m.WebSearchOpts(); !got.Enabled || got.Backend != "exa" || got.ExaKey != "fixture-exa" {
		t.Fatal("saved provider/key was not applied")
	}
	// A new manager must load all keys and the selected backend from PostgreSQL.
	reloaded := &Manager{pg: s.m.pg}
	reloaded.loadWebSearchSettings()
	if !reflect.DeepEqual(reloaded.WebSearch(), s.m.WebSearch()) {
		t.Fatal("persisted settings did not survive reload")
	}
	for _, backend := range []string{"anspire", "bocha", "bocha-ai", "exa", "firecrawl", "brave-free", "tavily", "ddgs"} {
		if err := s.m.SetWebSearch(webSearchPatch{WebSearchBackend: searchString(backend)}); err != nil {
			t.Fatal(err)
		}
		if !s.m.WebSearchOpts().Enabled {
			t.Fatalf("configured provider %s unexpectedly disabled", backend)
		}
	}
	if err := s.m.SetWebSearch(webSearchPatch{WebSearchBackend: searchString("bocha-ai"), BochaKey: searchString("")}); err != nil {
		t.Fatal(err)
	}
	if s.m.WebSearchOpts().Enabled || s.settingsPayload()["bocha_key_set"] != false {
		t.Fatal("cleared shared Bocha key still enabled AI search")
	}
	if err := s.m.SetWebSearch(webSearchPatch{WebSearchBackend: searchString("bocha")}); err != nil {
		t.Fatal(err)
	}
	if s.m.WebSearchOpts().Enabled || s.m.WebSearch().ExaKey != "fixture-exa" {
		t.Fatal("key clearing affected the wrong provider")
	}
	if err := s.m.SetWebSearch(webSearchPatch{WebSearchEnabled: searchBool(false), WebSearchBackend: searchString("exa")}); err != nil {
		t.Fatal(err)
	}
	if s.m.WebSearchOpts().Enabled {
		t.Fatal("global disable did not gate a configured backend")
	}
}

func TestWebSearchSettingsAtomicAndConcurrentPG(t *testing.T) {
	s, _ := authSecurityPG(t)
	if err := s.m.SetWebSearch(webSearchPatch{WebSearchEnabled: searchBool(true), WebSearchBackend: searchString("exa"), ExaKey: searchString("original")}); err != nil {
		t.Fatal(err)
	}
	before := s.m.WebSearch()
	if _, err := s.m.pg.Exec(`ALTER TABLE settings ADD CONSTRAINT reject_fixture CHECK(key <> 'exa_search_api_key' OR value <> 'reject-fixture')`); err != nil {
		t.Fatal(err)
	}
	err := s.m.SetWebSearch(webSearchPatch{WebSearchBackend: searchString("anspire"), AnspireKey: searchString("should-roll-back"), ExaKey: searchString("reject-fixture")})
	if err == nil || !reflect.DeepEqual(before, s.m.WebSearch()) {
		t.Fatal("failed transaction published a changed runtime configuration")
	}
	reloaded := &Manager{pg: s.m.pg}
	reloaded.loadWebSearchSettings()
	if !reflect.DeepEqual(before, reloaded.WebSearch()) {
		t.Fatal("failed transaction persisted a partial configuration")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, patch := range []webSearchPatch{{AnspireKey: searchString("concurrent-anspire")}, {FirecrawlKey: searchString("concurrent-firecrawl")}} {
		wg.Add(1)
		go func(p webSearchPatch) { defer wg.Done(); errs <- s.m.SetWebSearch(p) }(patch)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got := s.m.WebSearch()
	if got.AnspireKey != "concurrent-anspire" || got.FirecrawlKey != "concurrent-firecrawl" || got.ExaKey != "original" {
		t.Fatal("concurrent partial saves lost an unrelated provider key")
	}
}

func TestWebSearchProbeUsesSelectedDraftAndSavedConfiguration(t *testing.T) {
	stored := agent.WebSearchOpts{Backend: "exa", Proxy: "http://127.0.0.1:1080", ExaKey: "stored-exa", BochaKey: "stored-bocha"}
	s := &Server{m: &Manager{webSearch: stored}}
	for _, tc := range []struct{ body, backend, proxy, exa, bocha string }{
		{"", "exa", stored.Proxy, "stored-exa", "stored-bocha"},
		{`{"web_search_backend":"bocha-ai","web_search_proxy":"","bocha_search_api_key":"draft-bocha"}`, "bocha-ai", "", "stored-exa", "draft-bocha"},
		{`{"exa_search_api_key":""}`, "exa", stored.Proxy, "stored-exa", "stored-bocha"},
		{`{"exa_search_api_key":"draft-exa"}`, "exa", stored.Proxy, "draft-exa", "stored-bocha"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			called := false
			probe := func(ctx context.Context, o agent.WebSearchOpts, query string, limit int) ([]actool.SearchResult, error) {
				called = true
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 30*time.Second || query != "test" || limit != 3 {
					t.Fatal("probe did not preserve bounded test request")
				}
				if o.Backend != tc.backend || o.Proxy != tc.proxy || o.ExaKey != tc.exa || o.BochaKey != tc.bocha {
					t.Fatal("probe selected the wrong credentials or proxy")
				}
				return []actool.SearchResult{{Title: "Fixture", URL: "https://example.test", Position: 1}}, nil
			}
			w := httptest.NewRecorder()
			s.testWebSearchWith(w, httptest.NewRequest(http.MethodPost, "/api/settings/web-search/test", strings.NewReader(tc.body)), probe)
			if !called || w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
				t.Fatalf("probe response: %d %s", w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "stored-") || strings.Contains(w.Body.String(), "draft-") {
				t.Fatal("probe response exposed a key")
			}
			if !reflect.DeepEqual(stored, s.m.WebSearch()) {
				t.Fatal("testing unsaved fields mutated saved configuration")
			}
		})
	}
}

func TestWebSearchProbeRejectsInvalidConfigurationBeforeDispatch(t *testing.T) {
	s := &Server{m: &Manager{}}
	for _, body := range []string{`{"web_search_backend":"unknown"}`, `{"web_search_proxy":"file:///tmp/proxy"}`, `{"exa_search_api_key":"bad\r\nkey"}`, `{broken`} {
		w := httptest.NewRecorder()
		s.testWebSearchWith(w, httptest.NewRequest(http.MethodPost, "/api/settings/web-search/test", strings.NewReader(body)), func(context.Context, agent.WebSearchOpts, string, int) ([]actool.SearchResult, error) {
			t.Fatal("invalid configuration reached the provider")
			return nil, nil
		})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid config status %d", w.Code)
		}
	}
	for _, backend := range []string{"anspire", "bocha", "bocha-ai", "exa", "firecrawl"} {
		w := httptest.NewRecorder()
		s.testWebSearch(w, httptest.NewRequest(http.MethodPost, "/api/settings/web-search/test", strings.NewReader(`{"web_search_backend":"`+backend+`"}`)))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":false`) || !strings.Contains(w.Body.String(), "key") {
			t.Fatalf("missing key not rejected locally for %s: %s", backend, w.Body.String())
		}
	}
}

func TestWebSearchProbeEmptyErrorAndCancellation(t *testing.T) {
	s := &Server{m: &Manager{}}
	for _, tc := range []struct {
		name   string
		err    error
		cancel bool
	}{{"empty", nil, false}, {"provider error", errors.New("fixture unavailable"), false}, {"cancelled", context.Canceled, true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			r := httptest.NewRequest(http.MethodPost, "/api/settings/web-search/test", nil).WithContext(ctx)
			w := httptest.NewRecorder()
			s.testWebSearchWith(w, r, func(ctx context.Context, _ agent.WebSearchOpts, _ string, _ int) ([]actool.SearchResult, error) {
				if tc.cancel && !errors.Is(ctx.Err(), context.Canceled) {
					t.Fatal("request cancellation was lost")
				}
				return nil, tc.err
			})
			if !strings.Contains(w.Body.String(), `"ok":false`) {
				t.Fatalf("false success: %s", w.Body.String())
			}
		})
	}
}
