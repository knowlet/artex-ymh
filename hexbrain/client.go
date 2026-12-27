// Package hexbrain is a read-only HTTP client for the HexBrain API
// (https://hexbrainai.com): disclosed HackerOne bug bounty reports, testing
// playbooks, bypass and payload libraries, CVE checks and program attack
// surfaces.
//
// Access is read-only and needs an API key created at
// https://hexbrainai.com/account (Google sign-in). The key travels in the
// Authorization: Bearer header. Limits are 90 calls per minute and 200 a day
// per account.
//
// This package does not open sockets by itself beyond the single HTTPS call
// each method makes, keeps no state, and never logs the key.
package hexbrain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the public HexBrain origin.
	DefaultBaseURL = "https://hexbrainai.com"
	// DefaultTimeout bounds one API call when the caller does not supply a
	// client with its own timeout.
	DefaultTimeout = 30 * time.Second
	// maxBody bounds how much of a response body is read. A tool answer is
	// JSON; a runaway or hostile body must not exhaust memory.
	maxBody = 8 << 20
)

// Tools lists every REST/MCP tool the API documents (2026-12 snapshot).
var Tools = []string{
	"list_classes",
	"search_reports",
	"get_report",
	"get_testing_playbook",
	"get_program_history",
	"find_bypasses",
	"find_payloads",
	"plan_tests",
	"find_cves",
	"get_attack_surface",
	"get_cve",
}

// APIError is a response the API rejected. Message is the API's own sentence,
// which is written to say how to fix the request.
type APIError struct {
	Status  int
	Message string
	// RetryAfter is set on 429 answers.
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("hexbrain: HTTP %d", e.Status)
	}
	return fmt.Sprintf("hexbrain: HTTP %d: %s", e.Status, e.Message)
}

// RateLimit is the quota state the API reports on every answer.
type RateLimit struct {
	MinuteRemaining int
	MinuteReset     int // seconds until the minute window resets
	DayRemaining    int
}

// Client talks to one HexBrain origin.
type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

// New returns a client for the public origin. An empty key is allowed so that
// callers can construct a client before the operator supplies one; every call
// will then fail with a 401 APIError from the server.
func New(apiKey string) *Client {
	return &Client{BaseURL: DefaultBaseURL, APIKey: apiKey, HTTP: &http.Client{Timeout: DefaultTimeout}}
}

// Call runs one tool. args is sent as the JSON body (never nil: send {}).
// A non-2xx answer becomes an *APIError carrying the API's own message; any
// other failure is returned as-is. rate may be nil when the caller does not
// care about the quota headers.
func (c *Client) Call(ctx context.Context, tool string, args map[string]any, rate *RateLimit) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	return c.CallArgs(ctx, tool, args, rate)
}

// CallArgs is Call for a typed argument struct (the shapes in tools.go). A nil
// args sends an empty object.
func (c *Client) CallArgs(ctx context.Context, tool string, args any, rate *RateLimit) (json.RawMessage, error) {
	if !knownTool(tool) {
		return nil, fmt.Errorf("hexbrain: unknown tool %q", tool)
	}
	body, err := encodeArgs(args)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(c.baseURL(), "/")
	endpoint := base + "/api/v1/" + url.PathEscape(tool)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: DefaultTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("hexbrain: read answer: %w", err)
	}
	if rate != nil {
		*rate = readRateLimit(resp.Header)
	}
	if resp.StatusCode >= 300 {
		return nil, apiError(resp, raw)
	}
	if !json.Valid(raw) {
		return nil, errors.New("hexbrain: answer is not JSON")
	}
	return json.RawMessage(raw), nil
}

func (c *Client) baseURL() string {
	if c == nil || strings.TrimSpace(c.BaseURL) == "" {
		return DefaultBaseURL
	}
	return c.BaseURL
}

func apiError(resp *http.Response, raw []byte) *APIError {
	msg := ""
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) == nil {
		msg = strings.TrimSpace(parsed.Error)
	}
	out := &APIError{Status: resp.StatusCode, Message: msg}
	if resp.StatusCode == http.StatusTooManyRequests {
		if secs, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && secs > 0 {
			out.RetryAfter = time.Duration(secs) * time.Second
		}
	}
	return out
}

func readRateLimit(h http.Header) RateLimit {
	atoi := func(name string) int {
		n, _ := strconv.Atoi(strings.TrimSpace(h.Get(name)))
		return n
	}
	return RateLimit{
		MinuteRemaining: atoi("RateLimit-Remaining"),
		MinuteReset:     atoi("RateLimit-Reset"),
		DayRemaining:    atoi("X-RateLimit-Remaining-Day"),
	}
}

func knownTool(tool string) bool {
	for _, t := range Tools {
		if t == tool {
			return true
		}
	}
	return false
}

// encodeArgs encodes a tool argument struct, turning a nil value into the empty
// object the API expects.
func encodeArgs(args any) ([]byte, error) {
	if args == nil {
		return []byte("{}"), nil
	}
	switch v := args.(type) {
	case map[string]any:
		if v == nil {
			return []byte("{}"), nil
		}
	case *map[string]any:
		if v == nil {
			return []byte("{}"), nil
		}
	}
	b, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("hexbrain: encode arguments: %w", err)
	}
	if string(b) == "null" {
		return []byte("{}"), nil
	}
	return b, nil
}
