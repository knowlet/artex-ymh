package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	actool "github.com/Autumn-27/norma/tool"
)

var errInvalidWebSearch = errors.New("invalid web search settings")

// Pointers preserve the settings API contract: omitted/null means unchanged;
// an explicit empty key clears it. Probes use blank keys as stored-key fallback.
type webSearchPatch struct {
	WebSearchEnabled *bool   `json:"web_search_enabled"`
	WebSearchBackend *string `json:"web_search_backend"`
	WebSearchProxy   *string `json:"web_search_proxy"`
	BraveKey         *string `json:"brave_search_api_key"`
	TavilyKey        *string `json:"tavily_search_api_key"`
	AnspireKey       *string `json:"anspire_search_api_key"`
	BochaKey         *string `json:"bocha_search_api_key"`
	ExaKey           *string `json:"exa_search_api_key"`
	FirecrawlKey     *string `json:"firecrawl_search_api_key"`
}

func webSearchKeys(o *agent.WebSearchOpts) map[string]*string {
	return map[string]*string{
		settingBraveKey: &o.BraveKey, settingTavilyKey: &o.TavilyKey,
		"anspire_search_api_key": &o.AnspireKey, "bocha_search_api_key": &o.BochaKey,
		"exa_search_api_key": &o.ExaKey, "firecrawl_search_api_key": &o.FirecrawlKey,
	}
}

func (p webSearchPatch) keys() map[string]*string {
	return map[string]*string{
		settingBraveKey: p.BraveKey, settingTavilyKey: p.TavilyKey,
		"anspire_search_api_key": p.AnspireKey, "bocha_search_api_key": p.BochaKey,
		"exa_search_api_key": p.ExaKey, "firecrawl_search_api_key": p.FirecrawlKey,
	}
}

func (p webSearchPatch) hasChanges() bool {
	if p.WebSearchEnabled != nil || p.WebSearchBackend != nil || p.WebSearchProxy != nil {
		return true
	}
	for _, value := range p.keys() {
		if value != nil {
			return true
		}
	}
	return false
}

func (p webSearchPatch) apply(o agent.WebSearchOpts, probe bool) (agent.WebSearchOpts, error) {
	if p.WebSearchEnabled != nil {
		o.Enabled = *p.WebSearchEnabled
	}
	if p.WebSearchBackend != nil && (!probe || strings.TrimSpace(*p.WebSearchBackend) != "") {
		o.Backend = *p.WebSearchBackend
	}
	o.Backend = agent.NormalizeWebSearchBackend(o.Backend)
	if !agent.ValidWebSearchBackend(o.Backend) {
		return o, fmt.Errorf("%w: unknown backend", errInvalidWebSearch)
	}
	if p.WebSearchProxy != nil {
		o.Proxy = strings.TrimSpace(*p.WebSearchProxy)
		if o.Proxy != "" {
			u, err := url.Parse(o.Proxy)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
				return o, fmt.Errorf("%w: proxy must be an http, https or socks5 URL", errInvalidWebSearch)
			}
		}
	}
	keys := webSearchKeys(&o)
	for name, value := range p.keys() {
		if value == nil || (probe && strings.TrimSpace(*value) == "") {
			continue
		}
		v := strings.TrimSpace(*value)
		if len(v) > 8192 || strings.IndexFunc(v, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			return o, fmt.Errorf("%w: API key contains invalid characters or exceeds 8192 bytes", errInvalidWebSearch)
		}
		*keys[name] = v
	}
	return o, nil
}

func (m *Manager) loadWebSearchSettings() {
	o := agent.WebSearchOpts{Enabled: m.pg.GetBool(settingWebSearchOn, false), Backend: defaultWebSearchBackend}
	if v, ok, _ := m.pg.GetSetting(settingWebSearchBackend); ok {
		o.Backend = agent.NormalizeWebSearchBackend(v)
	}
	if v, ok, _ := m.pg.GetSetting(settingWebSearchProxy); ok {
		o.Proxy = v
	}
	for name, dst := range webSearchKeys(&o) {
		if v, ok, _ := m.pg.GetSetting(name); ok {
			*dst = v
		}
	}
	m.webSearch = o
}

// WebSearch returns a value snapshot; secrets are never part of settings JSON.
func (m *Manager) WebSearch() agent.WebSearchOpts {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o := m.webSearch
	o.Backend = agent.NormalizeWebSearchBackend(o.Backend)
	return o
}

func (m *Manager) WebSearchOpts() agent.WebSearchOpts {
	o := m.WebSearch()
	o.Enabled = o.Enabled && o.Configured()
	if o.Backend == deepSeekWebSearchBackend {
		o.DeepSeekBaseURL, o.DeepSeekAPIKey, o.DeepSeekModel = m.deepSeekSearchCreds()
	}
	return o
}

func (m *Manager) deepSeekSearchCreds() (baseURL, apiKey, model string) {
	p, err := m.pg.ActiveProfile()
	if err != nil || p == nil {
		return "", "", ""
	}
	return p.BaseURL, p.APIKey, p.Model
}

// SetWebSearch serializes partial updates and commits the complete search
// snapshot atomically. Failed persistence never publishes half-updated keys.
func (m *Manager) SetWebSearch(p webSearchPatch) error {
	m.webSearchMu.Lock()
	defer m.webSearchMu.Unlock()
	o, err := p.apply(m.WebSearch(), false)
	if err != nil {
		return err
	}
	values := map[string]string{
		settingWebSearchOn:      strconv.FormatBool(o.Enabled),
		settingWebSearchBackend: o.Backend, settingWebSearchProxy: o.Proxy,
	}
	for name, value := range webSearchKeys(&o) {
		values[name] = *value
	}
	tx, err := m.pg.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES ($1,$2)
ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, name, values[name]); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	m.mu.Lock()
	m.webSearch = o
	m.mu.Unlock()
	return nil
}

// testWebSearch deliberately makes one search when the operator clicks Test.
// Omitted proxy uses the saved value; an explicit empty proxy tests direct egress.
func (s *Server) testWebSearch(w http.ResponseWriter, r *http.Request) {
	s.testWebSearchWith(w, r, agent.ProbeWebSearch)
}

type webSearchProbe func(context.Context, agent.WebSearchOpts, string, int) ([]actool.SearchResult, error)

func (s *Server) testWebSearchWith(w http.ResponseWriter, r *http.Request, probe webSearchProbe) {
	var req webSearchPatch
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		writeErr(w, http.StatusBadRequest, "invalid web search request")
		return
	}
	o, err := req.apply(s.m.WebSearch(), true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	wall, query := 30*time.Second, "test"
	if o.Backend == deepSeekWebSearchBackend {
		o.DeepSeekBaseURL, o.DeepSeekAPIKey, o.DeepSeekModel = s.m.deepSeekSearchCreds()
		wall, query = 120*time.Second, "DeepSeek company official website"
	}
	ctx, cancel := context.WithTimeout(r.Context(), wall)
	defer cancel()
	results, err := probe(ctx, o, query, 3)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "backend": o.Backend})
		return
	}
	if len(results) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "搜索返回 0 条结果；服务已响应，但未能验证有可用搜索结果", "backend": o.Backend, "count": 0})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(results), "backend": o.Backend})
}
