package hexbrain

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func captureBody(t *testing.T) (*Client, func() string) {
	t.Helper()
	var body string
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		_, _ = w.Write([]byte(`{}`))
	})
	return c, func() string { return body }
}

func TestSearchReportsSendsOnlySetFields(t *testing.T) {
	c, body := captureBody(t)
	_, err := c.SearchReports(context.Background(), SearchReportsArgs{
		Query:  "oauth redirect_uri",
		Status: "valid",
		Limit:  5,
	}, nil)
	if err != nil {
		t.Fatalf("SearchReports: %v", err)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(body()), &sent); err != nil {
		t.Fatalf("body not JSON: %v (%s)", err, body())
	}
	if sent["query"] != "oauth redirect_uri" || sent["status"] != "valid" {
		t.Fatalf("sent = %v", sent)
	}
	if _, has := sent["topic"]; has {
		t.Fatalf("empty topic must be left out: %s", body())
	}
	if _, has := sent["min_bounty"]; has {
		t.Fatalf("zero min_bounty must be left out: %s", body())
	}
}

func TestSearchWriteupsFalseIsStillSent(t *testing.T) {
	c, body := captureBody(t)
	no := false
	if _, err := c.SearchReports(context.Background(), SearchReportsArgs{Query: "x", SearchWriteups: &no}, nil); err != nil {
		t.Fatalf("SearchReports: %v", err)
	}
	if !strings.Contains(body(), `"search_writeups":false`) {
		t.Fatalf("explicit false must be sent: %s", body())
	}
}

func TestRequiredArgumentsAreRefusedLocally(t *testing.T) {
	called := false
	_, c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
		_, _ = w.Write([]byte(`{}`))
	})
	ctx := context.Background()
	cases := []struct {
		name string
		call func() error
	}{
		{"get_report", func() error { _, err := c.GetReport(ctx, GetReportArgs{}, nil); return err }},
		{"get_testing_playbook", func() error { _, err := c.GetTestingPlaybook(ctx, PlaybookArgs{}, nil); return err }},
		{"get_program_history", func() error { _, err := c.GetProgramHistory(ctx, ProgramHistoryArgs{}, nil); return err }},
		{"plan_tests", func() error { _, err := c.PlanTests(ctx, PlanTestsArgs{}, nil); return err }},
		{"find_cves", func() error { _, err := c.FindCVEs(ctx, FindCVEsArgs{}, nil); return err }},
		{"get_attack_surface", func() error { _, err := c.GetAttackSurface(ctx, AttackSurfaceArgs{}, nil); return err }},
		{"get_cve", func() error { _, err := c.GetCVE(ctx, GetCVEArgs{}, nil); return err }},
	}
	for _, tc := range cases {
		err := tc.call()
		var argErr *ArgumentError
		if !errors.As(err, &argErr) {
			t.Fatalf("%s: err = %v, want *ArgumentError", tc.name, err)
		}
		if !strings.Contains(err.Error(), tc.name) {
			t.Fatalf("%s: message = %q", tc.name, err.Error())
		}
	}
	if called {
		t.Fatal("a refused call must not reach the network")
	}
}

func TestListClassesSendsEmptyObject(t *testing.T) {
	c, body := captureBody(t)
	if _, err := c.ListClasses(context.Background(), nil); err != nil {
		t.Fatalf("ListClasses: %v", err)
	}
	if body() != "{}" {
		t.Fatalf("body = %q", body())
	}
}

func TestFindPayloadsEmptyCallListsTopics(t *testing.T) {
	c, body := captureBody(t)
	if _, err := c.FindPayloads(context.Background(), PayloadArgs{}, nil); err != nil {
		t.Fatalf("FindPayloads: %v", err)
	}
	if body() != "{}" {
		t.Fatalf("body = %q", body())
	}
}

func TestFindBypassesSendsProtectionAndTopic(t *testing.T) {
	c, body := captureBody(t)
	if _, err := c.FindBypasses(context.Background(), BypassArgs{Protection: "waf", Topic: "xss"}, nil); err != nil {
		t.Fatalf("FindBypasses: %v", err)
	}
	if !strings.Contains(body(), `"protection":"waf"`) || !strings.Contains(body(), `"topic":"xss"`) {
		t.Fatalf("body = %s", body())
	}
}

func TestFindCVEsSendsTechnologies(t *testing.T) {
	c, body := captureBody(t)
	if _, err := c.FindCVEs(context.Background(), FindCVEsArgs{Technologies: []string{"nginx 1.18.0"}, OnlyExploited: true}, nil); err != nil {
		t.Fatalf("FindCVEs: %v", err)
	}
	if !strings.Contains(body(), `"technologies":["nginx 1.18.0"]`) || !strings.Contains(body(), `"only_exploited":true`) {
		t.Fatalf("body = %s", body())
	}
}

func TestEnumValuesMatchDocs(t *testing.T) {
	// The docs list these; a drift here would send a value the API rejects.
	want := map[string]int{"Severities": 4, "ReportStatuses": 5, "SearchSorts": 4, "Protections": 18}
	got := map[string]int{"Severities": len(Severities), "ReportStatuses": len(ReportStatuses), "SearchSorts": len(SearchSorts), "Protections": len(Protections)}
	for k, n := range want {
		if got[k] != n {
			t.Fatalf("%s = %d, want %d", k, got[k], n)
		}
	}
}
