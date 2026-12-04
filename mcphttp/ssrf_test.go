package mcphttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMCPDialPolicy(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	for _, tc := range []struct {
		address string
		blocked bool
	}{
		{"127.0.0.1:443", true},
		{"[::1]:443", true},
		{"169.254.169.254:80", true},
		{"100.100.100.200:80", true},
		{"[fd00:ec2::254]:80", true},
		{"[fd20:ce::254]:80", true},
		{"[::ffff:169.254.169.254]:80", true},
		{"[64:ff9b::169.254.169.254]:80", true},
		{"[64:ff9b::100.100.100.200]:80", true},
		{"[64:ff9b::127.0.0.1]:80", true},
		{"[64:ff9b::0.0.0.0]:80", true},
		{"0.0.0.0:80", true},
		{"224.0.0.1:80", true},
		{"10.0.0.5:443", false},
		{"192.168.1.20:443", false},
		{"[64:ff9b::8.8.8.8]:443", false},
		{"8.8.8.8:443", false},
	} {
		t.Run(tc.address, func(t *testing.T) {
			if got := checkDialAddress(tc.address, false) != nil; got != tc.blocked {
				t.Fatalf("blocked = %v, want %v", got, tc.blocked)
			}
		})
	}
	t.Setenv(AllowLocalTargetsEnv, "1")
	for _, address := range []string{"127.0.0.1:80", "[::1]:80", "169.254.169.254:80"} {
		if err := checkDialAddress(address, false); err != nil {
			t.Fatalf("opt-in local address %s: %v", address, err)
		}
	}
	for _, address := range []string{"0.0.0.0:80", "224.0.0.1:80", "[64:ff9b::0.0.0.0]:80"} {
		if err := checkDialAddress(address, false); err == nil {
			t.Fatalf("invalid address %s allowed", address)
		}
	}
	for _, address := range []string{
		"127.0.0.2:80", "[::1]:80", "169.254.169.254:80",
		"[fd00:ec2::254]:80", "[fd20:ce::254]:80",
		"[64:ff9b::127.0.0.1]:80", "8.8.8.8:80",
	} {
		if err := checkDialAddress(address, true); err == nil {
			t.Fatalf("managed loopback allowed %s", address)
		}
	}
	if err := checkDialAddress("127.0.0.1:80", true); err != nil {
		t.Fatalf("managed loopback rejected: %v", err)
	}
}

func TestMCPDefaultBlocksLocalJSONAndSSE(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := New(ctx, "blocked", srv.URL, nil, false); err == nil || !strings.Contains(err.Error(), "refusing to dial") {
		t.Fatalf("JSON client did not reject local dial: %v", err)
	}
	if _, err := New(ctx, "blocked", strings.Replace(srv.URL, "127.0.0.1", "localhost", 1), nil, false); err == nil || !strings.Contains(err.Error(), "refusing to dial") {
		t.Fatalf("DNS-resolved local client did not reject dial: %v", err)
	}
	if _, err := NewSSE(ctx, "blocked", srv.URL+"/sse", nil, false); err == nil || !strings.Contains(err.Error(), "refusing to dial") {
		t.Fatalf("SSE client did not reject local dial: %v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("local MCP received %d requests despite default guard", requests.Load())
	}
}

func TestManagedLoopbackPreservesInternalMCP(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodPost {
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		var request rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if request.ID == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":%q,"capabilities":{},"serverInfo":{"name":"penelope","version":"0"}}}`, request.ID, protocolVersion)
	}))
	defer srv.Close()
	client, err := NewManagedLoopback(t.Context(), "penelope", srv.URL, map[string]string{"Authorization": "Bearer fixture"})
	if err != nil {
		t.Fatalf("managed Penelope handshake: %v", err)
	}
	defer client.Close()
	if requests.Load() != 2 {
		t.Fatalf("managed handshake requests = %d, want initialize + notification", requests.Load())
	}
	for _, target := range []string{
		"http://localhost:8080", "http://127.0.0.2:8080", "https://127.0.0.1:8080",
		"http://127.0.0.1:8080/other", "http://127.0.0.1", "http://127.0.0.1:0",
	} {
		if _, err := NewManagedLoopback(t.Context(), "penelope", target, nil); err == nil {
			t.Fatalf("unmanaged URL accepted: %s", target)
		}
	}
}

func TestMCPTransportIgnoresProxyForDestinationGuard(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxied.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	transport := mcpTransport(false, false)
	if transport.Proxy != nil || transport.DialTLSContext != nil || transport.DialTLS != nil {
		t.Fatal("MCP transport retains a proxy or unguarded TLS dial path")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	_, _ = New(ctx, "remote", "http://mcp.invalid/", nil, false)
	if proxied.Load() != 0 {
		t.Fatalf("MCP request reached proxy %d times", proxied.Load())
	}
}
