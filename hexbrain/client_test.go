package hexbrain

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New("test-key")
	c.BaseURL = srv.URL
	return srv, c
}

func TestCallSendsKeyAndArguments(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("RateLimit-Remaining", "89")
		w.Header().Set("RateLimit-Reset", "42")
		w.Header().Set("X-RateLimit-Remaining-Day", "199")
		_, _ = w.Write([]byte(`{"reports":[{"id":341876}]}`))
	})
	var rate RateLimit
	out, err := c.Call(context.Background(), "search_reports", map[string]any{"query": "oauth redirect_uri"}, &rate)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if gotPath != "/api/v1/search_reports" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuth != "Bearer test-key" {
		t.Fatalf("auth = %q", gotAuth)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatalf("body not JSON: %v (%s)", err, gotBody)
	}
	if sent["query"] != "oauth redirect_uri" {
		t.Fatalf("body = %s", gotBody)
	}
	if !strings.Contains(string(out), "341876") {
		t.Fatalf("answer = %s", out)
	}
	if rate.MinuteRemaining != 89 || rate.MinuteReset != 42 || rate.DayRemaining != 199 {
		t.Fatalf("rate = %+v", rate)
	}
}

func TestCallNilArgumentsSendsEmptyObject(t *testing.T) {
	var gotBody string
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := c.Call(context.Background(), "list_classes", nil, nil); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if gotBody != "{}" {
		t.Fatalf("body = %q", gotBody)
	}
}

func TestCallUnknownToolIsRefusedLocally(t *testing.T) {
	called := false
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := c.Call(context.Background(), "drop_tables", nil, nil); err == nil {
		t.Fatal("unknown tool must fail")
	}
	if called {
		t.Fatal("unknown tool must not reach the network")
	}
}

func TestCallMapsAPIError(t *testing.T) {
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"This API needs a key."}`))
	})
	_, err := c.Call(context.Background(), "list_classes", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("status = %d", apiErr.Status)
	}
	if apiErr.Message != "This API needs a key." {
		t.Fatalf("message = %q", apiErr.Message)
	}
}

func TestCallReadsRetryAfterOn429(t *testing.T) {
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "17")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"slow down"}`))
	})
	_, err := c.Call(context.Background(), "list_classes", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if apiErr.RetryAfter != 17*time.Second {
		t.Fatalf("retry-after = %v", apiErr.RetryAfter)
	}
}

func TestCallRejectsNonJSONAnswer(t *testing.T) {
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not json</html>"))
	})
	if _, err := c.Call(context.Background(), "list_classes", nil, nil); err == nil {
		t.Fatal("non-JSON answer must fail")
	}
}

func TestCallWithoutKeySendsNoAuthorization(t *testing.T) {
	var hasAuth bool
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		hasAuth = r.Header.Get("Authorization") != ""
		_, _ = w.Write([]byte(`{}`))
	})
	c.APIKey = ""
	if _, err := c.Call(context.Background(), "list_classes", nil, nil); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if hasAuth {
		t.Fatal("empty key must not send an Authorization header")
	}
}

func TestCallUsesDefaultBaseURL(t *testing.T) {
	c := &Client{}
	if got := c.baseURL(); got != DefaultBaseURL {
		t.Fatalf("baseURL = %q", got)
	}
}
