package approvalreview

import (
	"testing"
	"time"
)

func TestSummarizeGovernance(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const scope = "action-policy-fixture"
	reviewers := []string{"a", "b"}
	obs := func(id, risk string) ReviewObservation {
		recommendation := "consider_approval"
		if risk == "unknown" {
			recommendation = "needs_investigation"
		}
		return ReviewObservation{
			ReviewerID: id, Scope: scope, Risk: risk, Recommendation: recommendation,
			ReviewedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute),
		}
	}
	mutate := func(o ReviewObservation, f func(*ReviewObservation)) ReviewObservation {
		f(&o)
		return o
	}
	for _, tc := range []struct {
		name           string
		observations   []ReviewObservation
		wantEscalation bool
		wantError      bool
		missing        int
	}{
		{"unanimous low still advisory", []ReviewObservation{obs("a", "low"), obs("b", "low")}, false, false, 0},
		{"missing reviewer", []ReviewObservation{obs("a", "low")}, true, false, 1},
		{"empty observations", nil, true, false, 2},
		{"risk disagreement", []ReviewObservation{obs("a", "low"), obs("b", "medium")}, true, false, 0},
		{"high risk", []ReviewObservation{obs("a", "high"), obs("b", "high")}, true, false, 0},
		{"unknown risk", []ReviewObservation{obs("a", "unknown"), obs("b", "unknown")}, true, false, 0},
		{"duplicate", []ReviewObservation{obs("a", "low"), obs("a", "low")}, true, true, 0},
		{"unexpected reviewer", []ReviewObservation{obs("c", "low")}, true, true, 0},
		{"stale scope", []ReviewObservation{mutate(obs("a", "low"), func(o *ReviewObservation) { o.Scope = "old" })}, true, true, 0},
		{"invalid risk", []ReviewObservation{obs("a", "safe")}, true, true, 0},
		{"denial despite low risk", []ReviewObservation{obs("a", "low"), mutate(obs("b", "low"), func(o *ReviewObservation) { o.Recommendation = "consider_denial" })}, true, false, 0},
		{"investigation despite low risk", []ReviewObservation{obs("a", "low"), mutate(obs("b", "low"), func(o *ReviewObservation) { o.Recommendation = "needs_investigation" })}, true, false, 0},
		{"invalid recommendation", []ReviewObservation{mutate(obs("a", "low"), func(o *ReviewObservation) { o.Recommendation = "" })}, true, true, 0},
		{"unknown approval inconsistency", []ReviewObservation{mutate(obs("a", "unknown"), func(o *ReviewObservation) { o.Recommendation = "consider_approval" })}, true, true, 0},
		{"expired at boundary", []ReviewObservation{mutate(obs("a", "low"), func(o *ReviewObservation) { o.ExpiresAt = now })}, true, true, 0},
		{"future review", []ReviewObservation{mutate(obs("a", "low"), func(o *ReviewObservation) { o.ReviewedAt = now.Add(time.Second) })}, true, true, 0},
		{"missing expiration", []ReviewObservation{mutate(obs("a", "low"), func(o *ReviewObservation) { o.ExpiresAt = time.Time{} })}, true, true, 0},
		{"missing review time", []ReviewObservation{mutate(obs("a", "low"), func(o *ReviewObservation) { o.ReviewedAt = time.Time{} })}, true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := SummarizeGovernance(now, scope, reviewers, tc.observations)
			if (err != nil) != tc.wantError || result.EscalationRequired != tc.wantEscalation || result.Missing != tc.missing {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
	result, err := SummarizeGovernance(now, scope, reviewers, []ReviewObservation{
		obs("a", "low"), mutate(obs("b", "high"), func(o *ReviewObservation) { o.Recommendation = "consider_denial" }),
	})
	if err != nil || !result.RiskDisagreement || !result.ElevatedRisk || !result.AdverseAdvice || !result.EscalationRequired {
		t.Fatalf("missing escalation reasons: %+v err=%v", result, err)
	}
}

func TestGovernanceRejectsInvalidReviewerSets(t *testing.T) {
	for _, reviewers := range [][]string{nil, {"a", "a"}, {" a"}, make([]string, MaxGovernanceReviewers+1)} {
		result, err := SummarizeGovernance(time.Now(), "scope", reviewers, nil)
		if err == nil || !result.EscalationRequired {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	}
	result, err := SummarizeGovernance(time.Time{}, "scope", []string{"a"}, nil)
	if err == nil || !result.EscalationRequired {
		t.Fatalf("zero current time accepted: %+v err=%v", result, err)
	}
}
