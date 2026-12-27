package hexbrain

import (
	"context"
	"encoding/json"
)

// The argument shapes below follow https://hexbrainai.com/docs (2026-12-27).
// Every field is optional except where the docs mark it required; the API
// fills in the documented defaults for anything left out. Enum values are
// listed as package variables so callers do not have to remember spelling.

// Severities are the values min_severity accepts.
var Severities = []string{"low", "medium", "high", "critical"}

// ReportStatuses are the values search_reports' status filter accepts.
var ReportStatuses = []string{"valid", "informative", "na", "duplicate", "spam"}

// SearchSorts are the values search_reports' sort accepts.
var SearchSorts = []string{"relevance", "votes", "bounty", "new"}

// Protections are the values find_bypasses' protection filter accepts.
var Protections = []string{
	"waf", "csp", "filter", "ssrf", "redirect", "2fa", "rate", "csrf", "cors",
	"access", "login", "verify", "upload", "path", "token", "sandbox", "fix", "other",
}

// SearchReportsArgs are the arguments of search_reports.
type SearchReportsArgs struct {
	Query          string `json:"query,omitempty"`
	Topic          string `json:"topic,omitempty"`
	Program        string `json:"program,omitempty"`
	MinSeverity    string `json:"min_severity,omitempty"`
	MinBounty      int    `json:"min_bounty,omitempty"`
	Status         string `json:"status,omitempty"`
	SearchWriteups *bool  `json:"search_writeups,omitempty"`
	Sort           string `json:"sort,omitempty"`
	Limit          int    `json:"limit,omitempty"`
	Offset         int    `json:"offset,omitempty"`
}

// GetReportArgs are the arguments of get_report. ID is required.
type GetReportArgs struct {
	ID       int64 `json:"id"`
	MaxChars int   `json:"max_chars,omitempty"`
}

// PlaybookArgs are the arguments of get_testing_playbook. Topic is required.
type PlaybookArgs struct {
	Topic        string `json:"topic"`
	Program      string `json:"program,omitempty"`
	Limit        int    `json:"limit,omitempty"`
	ExcerptChars int    `json:"excerpt_chars,omitempty"`
}

// ProgramHistoryArgs are the arguments of get_program_history. Program is
// required.
type ProgramHistoryArgs struct {
	Program string `json:"program"`
	Limit   int    `json:"limit,omitempty"`
}

// BypassArgs are the arguments of find_bypasses. All are optional: an empty
// call lists the protections and how many reports got past each.
type BypassArgs struct {
	Protection   string `json:"protection,omitempty"`
	BlockedBy    string `json:"blocked_by,omitempty"`
	Topic        string `json:"topic,omitempty"`
	Program      string `json:"program,omitempty"`
	Limit        int    `json:"limit,omitempty"`
	ExcerptChars int    `json:"excerpt_chars,omitempty"`
}

// PayloadArgs are the arguments of find_payloads. All are optional: an empty
// call lists the topics.
type PayloadArgs struct {
	Topic        string `json:"topic,omitempty"`
	Need         string `json:"need,omitempty"`
	Limit        int    `json:"limit,omitempty"`
	ExcerptChars int    `json:"excerpt_chars,omitempty"`
}

// PlanTestsArgs are the arguments of plan_tests. Feature is required.
type PlanTestsArgs struct {
	Feature string `json:"feature"`
	Program string `json:"program,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

// FindCVEsArgs are the arguments of find_cves. Technologies is required.
type FindCVEsArgs struct {
	Technologies  []string `json:"technologies"`
	OnlyExploited bool     `json:"only_exploited,omitempty"`
	MinSeverity   string   `json:"min_severity,omitempty"`
	Limit         int      `json:"limit,omitempty"`
}

// AttackSurfaceArgs are the arguments of get_attack_surface. Program is
// required.
type AttackSurfaceArgs struct {
	Program  string `json:"program"`
	Domain   string `json:"domain,omitempty"`
	Contains string `json:"contains,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}

// GetCVEArgs are the arguments of get_cve. ID is required.
type GetCVEArgs struct {
	ID string `json:"id"`
}

// ListClasses lists every vulnerability class with its report count and the
// HackerOne weaknesses inside it. It is the call that teaches the valid topic
// names to the other tools.
func (c *Client) ListClasses(ctx context.Context, rate *RateLimit) (json.RawMessage, error) {
	return c.CallArgs(ctx, "list_classes", nil, rate)
}

// SearchReports searches disclosed reports; it returns titles and metadata
// only. Use GetReport for the write-up.
func (c *Client) SearchReports(ctx context.Context, args SearchReportsArgs, rate *RateLimit) (json.RawMessage, error) {
	return c.CallArgs(ctx, "search_reports", args, rate)
}

// GetReport reads one report in full, including the write-up.
func (c *Client) GetReport(ctx context.Context, args GetReportArgs, rate *RateLimit) (json.RawMessage, error) {
	if args.ID <= 0 {
		return nil, missing("get_report", "id")
	}
	return c.CallArgs(ctx, "get_report", args, rate)
}

// GetTestingPlaybook returns the reports that show how a bug class was found
// before, with excerpts. This is the "attack module" for a class: what was
// attacked, what was sent, what proved the bug.
func (c *Client) GetTestingPlaybook(ctx context.Context, args PlaybookArgs, rate *RateLimit) (json.RawMessage, error) {
	if args.Topic == "" {
		return nil, missing("get_testing_playbook", "topic")
	}
	return c.CallArgs(ctx, "get_testing_playbook", args, rate)
}

// GetProgramHistory shows what has been reported on one program: classes,
// bounties, best reports.
func (c *Client) GetProgramHistory(ctx context.Context, args ProgramHistoryArgs, rate *RateLimit) (json.RawMessage, error) {
	if args.Program == "" {
		return nil, missing("get_program_history", "program")
	}
	return c.CallArgs(ctx, "get_program_history", args, rate)
}

// FindBypasses finds real reports where a protection was got past, with the
// payloads they quote.
func (c *Client) FindBypasses(ctx context.Context, args BypassArgs, rate *RateLimit) (json.RawMessage, error) {
	return c.CallArgs(ctx, "find_bypasses", args, rate)
}

// FindPayloads looks up ready-made payloads and techniques for a bug class.
func (c *Client) FindPayloads(ctx context.Context, args PayloadArgs, rate *RateLimit) (json.RawMessage, error) {
	return c.CallArgs(ctx, "find_payloads", args, rate)
}

// PlanTests turns a feature into the vulnerability classes worth testing.
func (c *Client) PlanTests(ctx context.Context, args PlanTestsArgs, rate *RateLimit) (json.RawMessage, error) {
	if args.Feature == "" {
		return nil, missing("plan_tests", "feature")
	}
	return c.CallArgs(ctx, "plan_tests", args, rate)
}

// FindCVEs returns known CVEs for the technologies found on a target, each
// with the request that confirms it.
func (c *Client) FindCVEs(ctx context.Context, args FindCVEsArgs, rate *RateLimit) (json.RawMessage, error) {
	if len(args.Technologies) == 0 {
		return nil, missing("find_cves", "technologies")
	}
	return c.CallArgs(ctx, "find_cves", args, rate)
}

// GetAttackSurface lists the subdomains known for a program. A host listed
// here is known to exist; it is not a statement of scope.
func (c *Client) GetAttackSurface(ctx context.Context, args AttackSurfaceArgs, rate *RateLimit) (json.RawMessage, error) {
	if args.Program == "" {
		return nil, missing("get_attack_surface", "program")
	}
	return c.CallArgs(ctx, "get_attack_surface", args, rate)
}

// GetCVE returns everything known about one CVE, including the public exploit
// code and the detection check.
func (c *Client) GetCVE(ctx context.Context, args GetCVEArgs, rate *RateLimit) (json.RawMessage, error) {
	if args.ID == "" {
		return nil, missing("get_cve", "id")
	}
	return c.CallArgs(ctx, "get_cve", args, rate)
}

// missing refuses a call whose required argument was left empty, without
// spending one of the account's daily queries on a 400.
func missing(tool, arg string) error {
	return &ArgumentError{Tool: tool, Argument: arg}
}

// ArgumentError is a call that was refused before it left the process.
type ArgumentError struct {
	Tool     string
	Argument string
}

func (e *ArgumentError) Error() string {
	return "hexbrain: " + e.Tool + " needs " + e.Argument
}
