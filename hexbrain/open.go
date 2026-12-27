package hexbrain

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// The open endpoints need no key: one report as data or as text, the feed of
// newly disclosed reports, the sitemap and llms.txt. They are rate limited by
// address (240 requests a minute at the time of writing) rather than by key.

// Report is one disclosed report as GET /report/<id>.json returns it. The
// fields were read off a live answer (report 341876) on 2026-12-27.
type Report struct {
	ID                   int64    `json:"id"`
	Title                string   `json:"title"`
	URL                  string   `json:"url"`
	Source               string   `json:"source"`
	Program              string   `json:"program"`
	Weakness             string   `json:"weakness"`
	WeaknessIsGuess      bool     `json:"weakness_is_guess"`
	VulnClass            string   `json:"vuln_class"`
	Severity             string   `json:"severity"`
	BountyUSD            *float64 `json:"bounty_usd"`
	Votes                int      `json:"votes"`
	Status               string   `json:"status"`
	Reporter             string   `json:"reporter"`
	Asset                string   `json:"asset"`
	AssetType            string   `json:"asset_type"`
	CVEIDs               []string `json:"cve_ids"`
	SubmittedAt          string   `json:"submitted_at"`
	DisclosedAt          string   `json:"disclosed_at"`
	RemovedFromHackerOne bool     `json:"removed_from_hackerone"`
	Summary              string   `json:"summary"`
	Writeup              string   `json:"writeup"`
	Note                 string   `json:"note"`
}

// Report fetches one report as data. It needs no API key.
func (c *Client) Report(ctx context.Context, id int64) (*Report, error) {
	if id <= 0 {
		return nil, fmt.Errorf("hexbrain: report id must be positive")
	}
	raw, err := c.get(ctx, "/report/"+strconv.FormatInt(id, 10)+".json")
	if err != nil {
		return nil, err
	}
	var out Report
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("hexbrain: decode report: %w", err)
	}
	return &out, nil
}

// ReportText fetches one report as plain text. It needs no API key.
func (c *Client) ReportText(ctx context.Context, id int64) (string, error) {
	if id <= 0 {
		return "", fmt.Errorf("hexbrain: report id must be positive")
	}
	raw, err := c.get(ctx, "/report/"+strconv.FormatInt(id, 10)+".md")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// Feed fetches the Atom feed of newly disclosed reports. program and class are
// optional filters (class is a vulnerability class id, not a display name).
func (c *Client) Feed(ctx context.Context, program, class string) (string, error) {
	q := url.Values{}
	if program != "" {
		q.Set("program", program)
	}
	if class != "" {
		q.Set("class", class)
	}
	path := "/feed"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	raw, err := c.get(ctx, path)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// get performs one unauthenticated GET against the open endpoints.
func (c *Client) get(ctx context.Context, path string) ([]byte, error) {
	endpoint := strings.TrimRight(c.baseURL(), "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, text/plain, */*")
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
	if resp.StatusCode >= 300 {
		return nil, apiError(resp, raw)
	}
	return raw, nil
}
