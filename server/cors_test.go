package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCorsPreflightOriginPolicy(t *testing.T) {
	cases := []struct {
		name, target, origin, forwardedProto, fetchSite, requestedMethod string
		secondOrigin                                                     bool
		allowed                                                          bool
		loopbackSSE                                                      bool
	}{
		{name: "same origin POST preflight", target: "http://example.com/api/tasks", origin: "http://example.com", requestedMethod: http.MethodPost, allowed: true},
		{name: "default port and host case", target: "http://example.com/api/tasks", origin: "http://EXAMPLE.com:80", allowed: true},
		{name: "TLS at proxy", target: "http://example.com/api/tasks", origin: "https://example.com", forwardedProto: "https", allowed: true},
		{name: "different scheme", target: "http://example.com/api/tasks", origin: "https://example.com"},
		{name: "different port", target: "http://example.com:8787/api/tasks", origin: "http://example.com:5173"},
		{name: "foreign origin", target: "http://example.com/api/tasks", origin: "https://evil.example"},
		{name: "spoofed fetch site", target: "http://example.com/api/tasks", origin: "https://evil.example", fetchSite: "same-origin"},
		{name: "malformed origin path", target: "http://example.com/api/tasks", origin: "http://example.com/other"},
		{name: "origin with credentials", target: "http://example.com/api/tasks", origin: "http://user@example.com"},
		{name: "null origin", target: "http://example.com/api/tasks", origin: "null"},
		{name: "multiple origins", target: "http://example.com/api/tasks", origin: "http://example.com", secondOrigin: true},
		{name: "no origin", target: "http://example.com/api/tasks"},
		{name: "dev console to backend", target: "http://127.0.0.1:8787/api/logs/stream", origin: "http://localhost:5173", allowed: true, loopbackSSE: true},
		{name: "dev IPv6", target: "http://[::1]:8787/api/logs/stream", origin: "http://[::1]:5173", allowed: true, loopbackSSE: true},
		{name: "remote site to loopback", target: "http://127.0.0.1:8787/api/logs/stream", origin: "http://evil.example"},
		{name: "loopback site to remote API", target: "http://example.com/api/tasks", origin: "http://localhost:5173"},
		{name: "lookalike localhost", target: "http://127.0.0.1:8787/api/tasks", origin: "http://localhost.evil.example:5173"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			h := cors(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reached = true
				w.WriteHeader(http.StatusUnauthorized)
			}))
			r := httptest.NewRequest(http.MethodOptions, tc.target, nil)
			if tc.origin != "" {
				r.Header.Add("Origin", tc.origin)
			}
			if tc.secondOrigin {
				r.Header.Add("Origin", "https://other.example")
			}
			if tc.forwardedProto != "" {
				r.Header.Set("X-Forwarded-Proto", tc.forwardedProto)
			}
			if tc.fetchSite != "" {
				r.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			if tc.requestedMethod != "" {
				r.Header.Set("Access-Control-Request-Method", tc.requestedMethod)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			if !strings.Contains(w.Header().Get("Vary"), "Origin") {
				t.Fatalf("Vary = %q, want Origin", w.Header().Get("Vary"))
			}
			if tc.allowed {
				if w.Code != http.StatusNoContent || reached {
					t.Fatalf("allowed preflight: status=%d, handler reached=%v", w.Code, reached)
				}
				if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.origin {
					t.Fatalf("Allow-Origin = %q, want %q", got, tc.origin)
				}
				methods := w.Header().Get("Access-Control-Allow-Methods")
				headers := w.Header().Get("Access-Control-Allow-Headers")
				if tc.loopbackSSE {
					if methods != "GET,OPTIONS" || headers != "Last-Event-ID" {
						t.Fatalf("dev SSE CORS permissions: methods=%q, headers=%q", methods, headers)
					}
				} else if !strings.Contains(methods, "POST") || !strings.Contains(headers, "Authorization") {
					t.Fatalf("same-origin CORS permissions: methods=%q, headers=%q", methods, headers)
				}
			} else {
				if w.Code != http.StatusUnauthorized || !reached {
					t.Fatalf("denied preflight: status=%d, handler reached=%v", w.Code, reached)
				}
				if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
					t.Fatalf("denied Allow-Origin = %q, want empty", got)
				}
			}
		})
	}
}

func TestCorsGetDoesNotAdvertiseWildcard(t *testing.T) {
	h := cors(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	for _, tc := range []struct {
		origin, want string
	}{
		{"http://localhost:5173", "http://localhost:5173"},
		{"https://evil.example", ""},
		{"", ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/logs/stream", nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || w.Header().Get("Access-Control-Allow-Origin") != tc.want {
			t.Fatalf("Origin %q: status=%d, Allow-Origin=%q; want 200, %q", tc.origin, w.Code, w.Header().Get("Access-Control-Allow-Origin"), tc.want)
		}
	}
}

func TestCorsForeignPreflightKeepsAPIAuth(t *testing.T) {
	s := &Server{}
	h := cors(s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	r := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:8787/api/tasks", nil)
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign preflight: status=%d, Allow-Origin=%q; want 401 and no CORS permission",
			w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestCorsLoopbackCrossPortOnlyReadOnlyStreams(t *testing.T) {
	cases := []struct {
		method, path, requestedMethod string
		allowed                       bool
	}{
		{http.MethodGet, "/api/logs/stream", "", true},
		{http.MethodOptions, "/api/update/stream", http.MethodGet, true},
		{http.MethodOptions, "/api/update/stream", http.MethodPost, false},
		{http.MethodGet, "/api/side-questions/abc/events", "", true},
		{http.MethodPost, "/api/logs/stream", "", false},
		{http.MethodGet, "/api/tasks", "", false},
		{http.MethodOptions, "/api/tasks", "", false},
		{http.MethodGet, "/api/logs/stream/extra", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path+" "+tc.requestedMethod, func(t *testing.T) {
			reached := false
			h := cors(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reached = true
				w.WriteHeader(http.StatusUnauthorized)
			}))
			r := httptest.NewRequest(tc.method, "http://127.0.0.1:8787"+tc.path, nil)
			r.Header.Set("Origin", "http://localhost:5173")
			if tc.requestedMethod != "" {
				r.Header.Set("Access-Control-Request-Method", tc.requestedMethod)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			got := w.Header().Get("Access-Control-Allow-Origin")
			if tc.allowed {
				if got != "http://localhost:5173" {
					t.Fatalf("Allow-Origin = %q, want dev origin", got)
				}
				if tc.method == http.MethodOptions && (w.Code != http.StatusNoContent || reached) {
					t.Fatalf("allowed preflight: status=%d, handler reached=%v", w.Code, reached)
				}
				if tc.method == http.MethodGet && (w.Code != http.StatusUnauthorized || !reached) {
					t.Fatalf("allowed GET still requires auth: status=%d, handler reached=%v", w.Code, reached)
				}
				if methods, headers := w.Header().Get("Access-Control-Allow-Methods"), w.Header().Get("Access-Control-Allow-Headers"); methods != "GET,OPTIONS" || headers != "Last-Event-ID" {
					t.Fatalf("dev SSE CORS permissions: methods=%q, headers=%q", methods, headers)
				}
			} else if got != "" || w.Code != http.StatusUnauthorized || !reached {
				t.Fatalf("denied request: Allow-Origin=%q, status=%d, handler reached=%v", got, w.Code, reached)
			}
		})
	}
}
