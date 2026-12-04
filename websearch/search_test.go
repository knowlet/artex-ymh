package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

const fixtureKey = "fixture-secret-key"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type requestFunc func(*http.Request) (*http.Response, error)

func (f requestFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// Only tests can remap the fixed provider host to a local fixture server. The
// original HTTPS host is kept in Host so wire-contract assertions can inspect it.
func fixtureClient(t *testing.T, handler http.HandlerFunc) *http.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, _ := url.Parse(server.URL)
	client, transport, err := newHTTPClient("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.CloseIdleConnections)
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" {
			return transport.RoundTrip(req)
		}
		copy := req.Clone(req.Context())
		localURL := *req.URL
		localURL.Scheme, localURL.Host = target.Scheme, target.Host
		copy.URL, copy.Host = &localURL, req.URL.Host
		return transport.RoundTrip(copy)
	})
	return client
}

func TestProviderWireContracts(t *testing.T) {
	query := "台灣 & security?"
	tests := []struct {
		backend, host, path, response, description string
		payload                                    map[string]any
	}{
		{
			backend: "anspire", host: "plugin.anspire.cn", path: "/api/ntsearch/search",
			response:    `{"query":"ignored","results":[{"title":"First","url":"https://example.com/one","content":"Anspire excerpt"}]}`,
			description: "Anspire excerpt",
		},
		{
			backend: "bocha", host: "api.bocha.cn", path: "/v1/web-search",
			response:    `{"code":200,"data":{"webPages":{"value":[{"name":"First","url":"https://example.com/one","summary":"Summary","snippet":"Snippet"}]}}}`,
			description: "Summary",
			payload:     map[string]any{"query": query, "count": float64(3), "summary": true, "freshness": "noLimit"},
		},
		{
			backend: "bocha-ai", host: "api.bocha.cn", path: "/v1/ai-search",
			response:    `{"code":"200","messages":[{"type":"answer","content_type":"text","content":"ignore answer"},{"type":"source","content_type":"image","content":"not JSON"},{"type":"source","content_type":"webpage","content":"{\"name\":\"First\",\"url\":\"https://example.com/one\",\"snippet\":\"AI source\"}"}]}`,
			description: "AI source",
			payload:     map[string]any{"query": query, "count": float64(3), "answer": false, "stream": false, "freshness": "noLimit"},
		},
		{
			backend: "exa", host: "api.exa.ai", path: "/search",
			response:    `{"results":[{"title":"First","url":"https://example.com/one","highlights":["First excerpt","Second excerpt"],"text":"Fallback"}]}`,
			description: "First excerpt\nSecond excerpt",
			payload: map[string]any{"query": query, "numResults": float64(3), "type": "auto",
				"contents": map[string]any{"highlights": map[string]any{"maxCharacters": float64(2000)}}},
		},
		{
			backend: "firecrawl", host: "api.firecrawl.dev", path: "/v2/search",
			response:    `{"success":true,"data":{"web":[{"title":"First","url":"https://example.com/one","description":"Search snippet","position":1}]}}`,
			description: "Search snippet",
			payload:     map[string]any{"query": query, "limit": float64(3), "sources": []any{map[string]any{"type": "web"}}, "timeout": float64(25000)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.backend, func(t *testing.T) {
			client := fixtureClient(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Host != tt.host || req.URL.Path != tt.path {
					t.Errorf("unexpected target: %s %s", req.Host, req.URL.Path)
				}
				if req.Header.Get("Accept") != "application/json" {
					t.Error("missing JSON Accept header")
				}
				if tt.backend == "exa" {
					if req.Header.Get("x-api-key") != fixtureKey || req.Header.Get("Authorization") != "" {
						t.Error("incorrect Exa authentication headers")
					}
				} else if req.Header.Get("Authorization") != "Bearer "+fixtureKey || req.Header.Get("x-api-key") != "" {
					t.Error("incorrect Bearer authentication headers")
				}
				if tt.backend == "anspire" {
					if req.Method != http.MethodGet || req.URL.Query().Get("query") != query || req.URL.Query().Get("top_k") != "10" || req.URL.Query().Get("search_type") != "web" || req.URL.Query().Get("region_mode") != "2" {
						t.Error("incorrect Anspire GET parameters")
					}
					if strings.Contains(req.URL.RawQuery, fixtureKey) {
						t.Error("API key leaked into URL")
					}
				} else {
					if req.Method != http.MethodPost || req.Header.Get("Content-Type") != "application/json" || req.URL.RawQuery != "" {
						t.Error("incorrect POST request")
					}
					var payload map[string]any
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || !reflect.DeepEqual(payload, tt.payload) {
						t.Errorf("unexpected payload: %v; decode error: %v", payload, err)
					}
				}
				_, _ = io.WriteString(w, tt.response)
			})
			results, err := search(context.Background(), Config{Backend: " " + strings.ToUpper(tt.backend) + " ", APIKey: fixtureKey}, query, 3, client)
			want := []Result{{Title: "First", URL: "https://example.com/one", Description: tt.description, Position: 1}}
			if err != nil || !reflect.DeepEqual(results, want) {
				t.Fatalf("results = %#v, error = %v; want %#v", results, err, want)
			}
		})
	}
}

func TestProviderEmptyResults(t *testing.T) {
	tests := []struct{ backend, response string }{
		{"anspire", `{"results":[]}`},
		{"bocha", `{"code":"200","data":{"webPages":{"value":[]}}}`},
		{"bocha", `{"code":200,"data":{}}`},
		{"bocha-ai", `{"code":200,"messages":[]}`},
		{"bocha-ai", `{"code":200,"messages":[{"type":"source","content_type":"webpage","content":"{}"}]}`},
		{"exa", `{"results":[]}`},
		{"firecrawl", `{"success":true,"data":{"web":[]}}`},
		{"firecrawl", `{"success":true,"data":{}}`},
	}
	for _, tt := range tests {
		t.Run(tt.backend+tt.response, func(t *testing.T) {
			client := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tt.response) })
			results, err := search(context.Background(), Config{Backend: tt.backend, APIKey: fixtureKey}, "example", 5, client)
			if err != nil || results == nil || len(results) != 0 {
				t.Fatalf("empty search must return []: results=%#v, error=%v", results, err)
			}
		})
	}
}

func TestProviderMalformedAndErrorEnvelopes(t *testing.T) {
	for _, backend := range []string{"anspire", "bocha", "bocha-ai", "exa", "firecrawl"} {
		for _, response := range []string{`{`, `null`, `{}`, `[]`, `{"error":"sensitive-query fixture-secret-key"}`} {
			t.Run(backend+response, func(t *testing.T) {
				assertResponseError(t, backend, response)
			})
		}
	}
	for _, tt := range []struct{ backend, response string }{
		{"anspire", `{"results":null}`},
		{"anspire", `{"results":"wrong shape"}`},
		{"bocha", `{"code":200,"data":null}`},
		{"bocha", `{"code":"429","message":"sensitive-query fixture-secret-key"}`},
		{"bocha", `{"code":200,"data":{"webPages":{"value":{}}}}`},
		{"bocha-ai", `{"code":200,"messages":null}`},
		{"bocha-ai", `{"code":"403","msg":"sensitive-query fixture-secret-key"}`},
		{"bocha-ai", `{"code":200,"messages":[{"type":"source","content_type":"webpage","content":"not JSON"}]}`},
		{"bocha-ai", `{"code":200,"messages":[{"type":"source","content_type":"webpage","content":"{\"value\":{}}"}]}`},
		{"exa", `{"results":null}`},
		{"exa", `{"results":[],"error":"sensitive-query fixture-secret-key"}`},
		{"firecrawl", `{"success":false,"error":"sensitive-query fixture-secret-key"}`},
		{"firecrawl", `{"success":true,"data":null}`},
		{"firecrawl", `{"success":true,"data":[]}`},
	} {
		t.Run(tt.backend+tt.response, func(t *testing.T) { assertResponseError(t, tt.backend, tt.response) })
	}
}

func assertResponseError(t *testing.T, backend, response string) {
	t.Helper()
	client := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, response) })
	_, err := search(context.Background(), Config{Backend: backend, APIKey: fixtureKey}, "sensitive-query", 5, client)
	if err == nil {
		t.Fatal("malformed/error response reported success")
	}
	assertNoSecrets(t, err)
}

func TestBochaAISourceShapesAndSnippetFallback(t *testing.T) {
	response := `{"code":200,"messages":[{"type":"source","content_type":"webpage","content":"{\"name\":\"One\",\"url\":\"https://example.com/one\",\"summary\":\"   \",\"snippet\":\"Fallback\"}"},{"type":"source","content_type":"webpage","content":"{\"value\":[{\"name\":\"Two\",\"url\":\"https://example.com/two\",\"summary\":\"Second\"}]}"}]}`
	results, err := decodeResults("bocha-ai", []byte(response))
	if err != nil || len(results) != 2 || results[0].Description != "Fallback" || results[1].Description != "Second" {
		t.Fatalf("source page/value mapping failed: %#v %v", results, err)
	}
	results, err = decodeResults("exa", []byte(`{"results":[{"url":"https://example.com/one","text":"Text fallback"},{"url":"https://example.com/two","highlights":[" "],"text":"","summary":"Summary fallback"}]}`))
	if err != nil || len(results) != 2 || results[0].Description != "Text fallback" || results[1].Description != "Summary fallback" {
		t.Fatalf("Exa content fallback failed: %#v %v", results, err)
	}
}

func TestHTTPErrorsAreBoundedAndPrivate(t *testing.T) {
	for _, status := range []int{401, 403, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			client := fixtureClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":"sensitive-query fixture-secret-key proxy-password"}`)
			})
			_, err := search(context.Background(), Config{Backend: "exa", APIKey: fixtureKey}, "sensitive-query", 5, client)
			if err == nil || !strings.Contains(err.Error(), fmt.Sprint(status)) {
				t.Fatalf("expected HTTP status error, got %v", err)
			}
			assertNoSecrets(t, err)
		})
	}
	client := requestFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("https://provider/?query=sensitive-query&key=fixture-secret-key via proxy-password")
	})
	_, err := search(context.Background(), Config{Backend: "anspire", APIKey: fixtureKey}, "sensitive-query", 5, client)
	if err == nil {
		t.Fatal("transport error reported success")
	}
	assertNoSecrets(t, err)
}

func assertNoSecrets(t *testing.T, err error) {
	t.Helper()
	for _, secret := range []string{"sensitive-query", fixtureKey, "proxy-password"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error exposes request/response secrets: %v", err)
		}
	}
}

func TestSearchQueryAndResultCountBounds(t *testing.T) {
	called := false
	noIO := requestFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unexpected request")
	})
	for _, tt := range []struct{ backend, query, key string }{
		{"unknown", "example", fixtureKey}, {"exa", " \t", fixtureKey}, {"exa", "bad\xff", fixtureKey},
		{"anspire", strings.Repeat("台", 65), fixtureKey}, {"firecrawl", strings.Repeat("台", 501), fixtureKey},
		{"bocha", strings.Repeat("台", 4097), fixtureKey}, {"bocha-ai", strings.Repeat("台", 4097), fixtureKey},
		{"exa", strings.Repeat("台", 4097), fixtureKey}, {"exa", "example", ""}, {"exa", "example", "key\r\ninjection"},
	} {
		if _, err := search(context.Background(), Config{Backend: tt.backend, APIKey: tt.key}, tt.query, 5, noIO); err == nil {
			t.Errorf("invalid %s input accepted", tt.backend)
		}
	}
	if called {
		t.Fatal("invalid input caused network I/O")
	}
	for _, tt := range []struct{ input, expected int }{{0, 5}, {-1, 5}, {3, 3}, {100, 20}} {
		t.Run(fmt.Sprint(tt.input), func(t *testing.T) {
			client := fixtureClient(t, func(w http.ResponseWriter, req *http.Request) {
				var body struct {
					NumResults int `json:"numResults"`
				}
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.NumResults != tt.expected {
					t.Errorf("upstream count=%d, want %d (error=%v)", body.NumResults, tt.expected, err)
				}
				rows := make([]map[string]string, 30)
				for i := range rows {
					rows[i] = map[string]string{"title": fmt.Sprint(i), "url": fmt.Sprintf("https://example.com/%d", i)}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"results": rows})
			})
			results, err := search(context.Background(), Config{Backend: "exa", APIKey: fixtureKey}, "example", tt.input, client)
			if err != nil || len(results) != tt.expected || results[len(results)-1].Position != tt.expected {
				t.Fatalf("wrong result cap/rank: %#v %v", results, err)
			}
		})
	}
	for _, tt := range []struct {
		input    int
		expected string
	}{{1, "10"}, {10, "10"}, {11, "20"}, {100, "20"}} {
		client := fixtureClient(t, func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Query().Get("top_k") != tt.expected || utf8.RuneCountInString(req.URL.Query().Get("query")) != 64 {
				t.Errorf("wrong Anspire query/bucket for limit %d", tt.input)
			}
			_, _ = io.WriteString(w, `{"results":[]}`)
		})
		if _, err := search(context.Background(), Config{Backend: "anspire", APIKey: fixtureKey}, strings.Repeat("台", 64), tt.input, client); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResultNormalizationPreservesRankAndUTF8(t *testing.T) {
	input := []Result{
		{URL: "javascript:alert(1)"}, {URL: "https://example.com/" + strings.Repeat("a", 8193)},
		{URL: "https://user:password@example.com/"}, {URL: "https:///missing-host"},
		{Title: strings.Repeat("台", 501), URL: " https://example.com/valid ", Description: strings.Repeat("灣", 2001)},
		{Title: "bad\xfftitle", URL: "https://example.com/second", Description: "bad\xffsnippet"},
	}
	results := normalizeResults(input, 20)
	if len(results) != 2 || results[0].Position != 5 || results[1].Position != 6 || results[0].URL != "https://example.com/valid" {
		t.Fatalf("invalid URL filtering changed rank: %#v", results)
	}
	if utf8.RuneCountInString(results[0].Title) != 500 || utf8.RuneCountInString(results[0].Description) != 2000 {
		t.Fatal("result content not bounded in Unicode characters")
	}
	for _, r := range results {
		if !utf8.ValidString(r.Title) || !utf8.ValidString(r.Description) {
			t.Fatal("normalization produced invalid UTF-8")
		}
	}
}

type observedBody struct {
	io.Reader
	closed bool
}

func (b *observedBody) Close() error { b.closed = true; return nil }

func TestResponseBodySizeAndCleanup(t *testing.T) {
	for _, tt := range []struct {
		name, response string
		status         int
		wantError      bool
	}{
		{"oversized", strings.Repeat("x", 2<<20+1), 200, true},
		{"invalid", "{", 200, true}, {"http-error", "private body", 500, true},
		{"success", `{"results":[]}`, 200, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := &observedBody{Reader: strings.NewReader(tt.response)}
			client := requestFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tt.status, Body: body}, nil
			})
			_, err := search(context.Background(), Config{Backend: "exa", APIKey: fixtureKey}, "example", 5, client)
			if (err != nil) != tt.wantError || !body.closed {
				t.Fatalf("error=%v closed=%t", err, body.closed)
			}
			if tt.name == "oversized" && !strings.Contains(err.Error(), "size limit") {
				t.Fatalf("oversized response was parsed instead of bounded: %v", err)
			}
		})
	}
}

func TestSearchCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	client := fixtureClient(t, func(_ http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		close(started)
		select {
		case <-req.Context().Done():
		case <-release:
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := search(ctx, Config{Backend: "exa", APIKey: fixtureKey}, "example", 5, client)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("fixture request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation identity lost: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("search ignored cancellation")
	}
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	_, err := search(expired, Config{Backend: "exa", APIKey: fixtureKey}, "example", 5, client)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline identity lost: %v", err)
	}
}

func TestRedirectsCannotForwardCredentials(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Add(1)
		_, _ = io.WriteString(w, `{"results":[]}`)
	}))
	defer target.Close()
	for _, backend := range []string{"exa", "anspire"} {
		t.Run(backend, func(t *testing.T) {
			var initial atomic.Int32
			client := fixtureClient(t, func(w http.ResponseWriter, req *http.Request) {
				initial.Add(1)
				http.Redirect(w, req, target.URL+"/steal", http.StatusTemporaryRedirect)
			})
			_, err := search(context.Background(), Config{Backend: backend, APIKey: fixtureKey}, "sensitive-query", 5, client)
			if err == nil || initial.Load() != 1 || redirected.Load() != 0 {
				t.Fatalf("redirect followed or retried: initial=%d target=%d error=%v", initial.Load(), redirected.Load(), err)
			}
			assertNoSecrets(t, err)
		})
	}
}

func TestProxyValidationAndDirectDefault(t *testing.T) {
	for _, proxy := range []string{"localhost:8080", "ftp://user:proxy-password@localhost:80", "http://", "http://localhost:99999", "http://localhost/path", "http://localhost/?token=proxy-password", "http://localhost/#fragment", "http://bad host:80"} {
		_, err := Search(context.Background(), Config{Backend: "exa", APIKey: fixtureKey, Proxy: proxy}, "sensitive-query", 5)
		if err == nil {
			t.Errorf("invalid proxy accepted: %q", proxy)
		} else {
			assertNoSecrets(t, err)
		}
	}
	for _, scheme := range []string{"http", "https", "socks5"} {
		_, transport, err := newHTTPClient(scheme + "://user:proxy-password@127.0.0.1:8080")
		if err != nil {
			t.Fatal(err)
		}
		p, err := transport.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "api.exa.ai"}})
		transport.CloseIdleConnections()
		if err != nil || p.Scheme != scheme || p.Hostname() != "127.0.0.1" {
			t.Fatalf("dedicated proxy not applied: %v %v", p, err)
		}
	}
	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { proxyCalls.Add(1); w.WriteHeader(500) }))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("ALL_PROXY", proxy.URL)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "direct") }))
	defer endpoint.Close()
	endpointURL, _ := url.Parse(endpoint.URL)
	client, transport, err := newHTTPClient("")
	if err != nil {
		t.Fatal(err)
	}
	defer transport.CloseIdleConnections()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, endpointURL.Host)
	}
	resp, err := client.Get("http://search.example.invalid/probe")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "direct" || proxyCalls.Load() != 0 || transport.Proxy != nil || client.Timeout > 30*time.Second {
		t.Fatal("empty dedicated proxy must ignore environment proxies and retain a bounded timeout")
	}
}

func TestHTTPProxyAuthenticationAndTLSVerification(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.String() != "http://search.example.invalid/probe" || req.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNzd29yZA==" {
			t.Error("HTTP proxy request lost target or authentication")
		}
		_, _ = io.WriteString(w, "proxied")
	}))
	defer proxy.Close()
	p, _ := url.Parse(proxy.URL)
	p.User = url.UserPassword("user", "password")
	client, transport, err := newHTTPClient(p.String())
	if err != nil {
		t.Fatal(err)
	}
	defer transport.CloseIdleConnections()
	resp, err := client.Get("http://search.example.invalid/probe")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "proxied" {
		t.Fatal("dedicated HTTP proxy was not used")
	}
	secure := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("untrusted TLS certificate accepted") }))
	defer secure.Close()
	client, transport, err = newHTTPClient("")
	if err != nil {
		t.Fatal(err)
	}
	defer transport.CloseIdleConnections()
	if resp, err := client.Get(secure.URL); err == nil {
		_ = resp.Body.Close()
		t.Fatal("TLS verification was disabled")
	}
}
