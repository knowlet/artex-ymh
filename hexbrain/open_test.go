package hexbrain

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// The sample below is the first 400 bytes of a live answer for report 341876
// (fetched 2026-12-27); only the fields the struct declares are kept.
const sampleReport = `{
  "id": 341876,
  "title": "SSRF in Exchange leads to ROOT access in all instances",
  "url": "https://hexbrainai.com/report/341876",
  "source": "https://hackerone.com/reports/341876",
  "program": "Shopify",
  "weakness": "Server-Side Request Forgery (SSRF)",
  "weakness_is_guess": false,
  "vuln_class": "Server-Side Request Forgery",
  "severity": "medium",
  "bounty_usd": null,
  "votes": 587,
  "status": "Valid",
  "reporter": "0xacb",
  "asset": "exchangemarketplace.com",
  "asset_type": "URL",
  "cve_ids": [],
  "submitted_at": "2018-04-22T23:39:53.445Z",
  "disclosed_at": "2018-05-23T21:09:28.855Z",
  "removed_from_hackerone": false,
  "summary": "Shopify infrastructure",
  "writeup": "## Steps",
  "note": "Disclosed publicly on HackerOne."
}`

func TestReportDecodesOpenEndpoint(t *testing.T) {
	var gotPath string
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Header.Get("Authorization") != "" {
			t.Errorf("open endpoint must not send a key")
		}
		_, _ = w.Write([]byte(sampleReport))
	})
	rep, err := c.Report(context.Background(), 341876)
	if err != nil {
		t.Fatalf("Report: %v", err)
	}
	if gotPath != "/report/341876.json" {
		t.Fatalf("path = %q", gotPath)
	}
	if rep.ID != 341876 || rep.Program != "Shopify" || rep.Votes != 587 {
		t.Fatalf("report = %+v", rep)
	}
	if rep.BountyUSD != nil {
		t.Fatalf("null bounty must decode to nil, got %v", *rep.BountyUSD)
	}
}

func TestReportText(t *testing.T) {
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/report/9.md" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte("# report 9"))
	})
	txt, err := c.ReportText(context.Background(), 9)
	if err != nil {
		t.Fatalf("ReportText: %v", err)
	}
	if txt != "# report 9" {
		t.Fatalf("text = %q", txt)
	}
}

func TestFeedPassesFilters(t *testing.T) {
	var gotQuery string
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte("<feed></feed>"))
	})
	if _, err := c.Feed(context.Background(), "Shopify", "ssrf"); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if gotQuery != "class=ssrf&program=Shopify" {
		t.Fatalf("query = %q", gotQuery)
	}
}

func TestReportRejectsBadID(t *testing.T) {
	c := New("")
	if _, err := c.Report(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "positive") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenEndpointMissIsAPIError(t *testing.T) {
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"no such report"}`))
	})
	_, err := c.Report(context.Background(), 1)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
		t.Fatalf("err = %v", err)
	}
}
