// Package websearch adapts additional search providers to one bounded result format.
package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxResponseBytes = 2 << 20
	maxQueryRunes    = 4096
	maxResults       = 20
	maxTitleRunes    = 500
	maxSnippetRunes  = 2000
	maxURLBytes      = 8192
	requestTimeout   = 30 * time.Second
)

// Config contains the selected provider, its credential and an optional dedicated
// search proxy. An empty Proxy makes a direct connection, ignoring proxy env vars.
type Config struct {
	Backend string
	APIKey  string
	Proxy   string
}

// Result is a ranked search hit. Position is the provider's original result order.
type Result struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Position    int    `json:"position"`
}

// Supports reports whether this package implements the backend.
func Supports(backend string) bool {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "anspire", "bocha", "bocha-ai", "exa", "firecrawl":
		return true
	default:
		return false
	}
}

// Search performs one authenticated request to the selected provider. It never
// retries or falls back to another provider. Nonpositive limits default to five;
// limits above twenty are capped. API credentials and provider responses are not
// included in errors.
func Search(ctx context.Context, cfg Config, query string, limit int) ([]Result, error) {
	client, transport, err := newHTTPClient(cfg.Proxy)
	if err != nil {
		return nil, err
	}
	defer transport.CloseIdleConnections()
	return search(ctx, cfg, query, limit, client)
}

type requester interface {
	Do(*http.Request) (*http.Response, error)
}

func search(ctx context.Context, cfg Config, query string, limit int, client requester) ([]Result, error) {
	backend := strings.ToLower(strings.TrimSpace(cfg.Backend))
	if !Supports(backend) {
		return nil, errors.New("unsupported search provider")
	}
	query = strings.TrimSpace(query)
	if query == "" || !utf8.ValidString(query) {
		return nil, errors.New("search query must be nonempty valid UTF-8")
	}
	queryLimit := maxQueryRunes
	if backend == "anspire" {
		queryLimit = 64
	} else if backend == "firecrawl" {
		queryLimit = 500
	}
	if utf8.RuneCountInString(query) > queryLimit {
		return nil, fmt.Errorf("%s search query exceeds %d characters", backend, queryLimit)
	}
	key := strings.TrimSpace(cfg.APIKey)
	if key == "" || strings.ContainsFunc(key, func(r rune) bool { return r < 32 || r == 127 }) {
		return nil, errors.New("search API key is missing or invalid")
	}
	if limit <= 0 {
		limit = 5
	} else if limit > maxResults {
		limit = maxResults
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := makeRequest(ctx, backend, key, query, limit)
	if err != nil {
		return nil, errors.New("could not build search request")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, requestError(ctx, backend, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s search returned HTTP %d", backend, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, requestError(ctx, backend, err)
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("%s search response exceeds size limit", backend)
	}
	results, err := decodeResults(backend, data)
	if err != nil {
		return nil, fmt.Errorf("%s search: %w", backend, err)
	}
	return normalizeResults(results, limit), nil
}

func requestError(ctx context.Context, backend string, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s search: %w", backend, ctx.Err())
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return fmt.Errorf("%s search timed out", backend)
	}
	// Transport errors may contain the complete query URL or proxy credentials.
	return fmt.Errorf("%s search request failed", backend)
}

func makeRequest(ctx context.Context, backend, key, query string, limit int) (*http.Request, error) {
	var endpoint string
	var payload any
	switch backend {
	case "anspire":
		bucket := 10
		if limit > 10 {
			bucket = 20
		}
		params := url.Values{
			"query": {query}, "top_k": {strconv.Itoa(bucket)},
			"search_type": {"web"}, "region_mode": {"2"},
		}
		endpoint = "https://plugin.anspire.cn/api/ntsearch/search?" + params.Encode()
	case "bocha":
		endpoint = "https://api.bocha.cn/v1/web-search"
		payload = map[string]any{"query": query, "count": limit, "summary": true, "freshness": "noLimit"}
	case "bocha-ai":
		endpoint = "https://api.bocha.cn/v1/ai-search"
		payload = map[string]any{"query": query, "count": limit, "answer": false, "stream": false, "freshness": "noLimit"}
	case "exa":
		endpoint = "https://api.exa.ai/search"
		payload = map[string]any{
			"query": query, "numResults": limit, "type": "auto",
			"contents": map[string]any{"highlights": map[string]int{"maxCharacters": maxSnippetRunes}},
		}
	case "firecrawl":
		endpoint = "https://api.firecrawl.dev/v2/search"
		payload = map[string]any{
			"query": query, "limit": limit, "sources": []map[string]string{{"type": "web"}},
			"timeout": 25000,
		}
	}
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		method, body = http.MethodPost, bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if backend == "exa" {
		req.Header.Set("x-api-key", key)
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return req, nil
}

func newHTTPClient(proxy string) (*http.Client, *http.Transport, error) {
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          2,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	if proxy = strings.TrimSpace(proxy); proxy != "" {
		p, err := url.Parse(proxy)
		if err != nil || p.Hostname() == "" || p.Opaque != "" || p.RawQuery != "" || p.Fragment != "" || (p.Path != "" && p.Path != "/") {
			return nil, nil, errors.New("invalid search proxy URL")
		}
		p.Scheme = strings.ToLower(p.Scheme)
		if p.Scheme != "http" && p.Scheme != "https" && p.Scheme != "socks5" {
			return nil, nil, errors.New("search proxy must use http, https or socks5")
		}
		if !validPort(p) {
			return nil, nil, errors.New("invalid search proxy port")
		}
		transport.Proxy = http.ProxyURL(p)
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   requestTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client, transport, nil
}

func normalizeResults(results []Result, limit int) []Result {
	out := make([]Result, 0, min(limit, len(results)))
	for i, result := range results {
		result.URL = strings.TrimSpace(result.URL)
		if len(result.URL) > maxURLBytes || !utf8.ValidString(result.URL) {
			continue
		}
		u, err := url.Parse(result.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || !validPort(u) || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		result.Title = truncate(result.Title, maxTitleRunes)
		result.Description = truncate(result.Description, maxSnippetRunes)
		result.Position = i + 1
		out = append(out, result)
		if len(out) == limit {
			break
		}
	}
	return out
}

func validPort(u *url.URL) bool {
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() == "" {
		return true
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port >= 1 && port <= 65535
}

func truncate(value string, limit int) string {
	value = strings.TrimSpace(strings.ToValidUTF8(value, ""))
	for i := range value {
		if limit == 0 {
			return value[:i]
		}
		limit--
	}
	return value
}
