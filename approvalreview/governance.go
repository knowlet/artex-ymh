package approvalreview

import (
	"errors"
	"strings"
	"time"
)

const MaxGovernanceReviewers = 8

// ReviewObservation contains only advisory metadata. Identity, scope and
// timestamps must come from trusted review records, never model output.
// Scope identifies the immutable action and effective policy snapshot,
// independently of the profile-specific advisory fingerprint.
type ReviewObservation struct {
	ReviewerID     string
	Scope          string
	Risk           string
	Recommendation string
	ReviewedAt     time.Time
	ExpiresAt      time.Time
}

// GovernanceSummary is for human review only. Even a summary without
// escalation requirements cannot authorize an action.
type GovernanceSummary struct {
	Received           int
	Missing            int
	EscalationRequired bool
	RiskDisagreement   bool
	ElevatedRisk       bool
	AdverseAdvice      bool
}

// SummarizeGovernance conservatively aggregates independent advisory records.
// The caller supplies the current trusted time and policy-bounded expiration
// timestamps. Invalid inputs always return an escalation-required result.
// This function never dispatches agents, executes tools or grants approval.
func SummarizeGovernance(now time.Time, scope string, reviewers []string, observations []ReviewObservation) (GovernanceSummary, error) {
	fail := GovernanceSummary{EscalationRequired: true}
	if now.IsZero() || !validGovernanceID(scope) || len(reviewers) == 0 || len(reviewers) > MaxGovernanceReviewers || len(observations) > len(reviewers) {
		return fail, errors.New("invalid governance review set")
	}
	expected := make(map[string]bool, len(reviewers))
	for _, id := range reviewers {
		if !validGovernanceID(id) || expected[id] {
			return fail, errors.New("invalid or duplicate expected reviewer")
		}
		expected[id] = true
	}
	summary := GovernanceSummary{Missing: len(reviewers) - len(observations), Received: len(observations)}
	firstRisk := ""
	for _, observation := range observations {
		if observation.Scope != scope || !expected[observation.ReviewerID] {
			return fail, errors.New("unexpected, duplicate or stale review")
		}
		if observation.ReviewedAt.IsZero() || observation.ExpiresAt.IsZero() ||
			observation.ReviewedAt.After(now) || !observation.ExpiresAt.After(now) ||
			!observation.ExpiresAt.After(observation.ReviewedAt) {
			return fail, errors.New("invalid or expired review timestamps")
		}
		delete(expected, observation.ReviewerID)
		switch observation.Risk {
		case "low", "medium":
		case "high", "critical", "unknown":
			summary.ElevatedRisk = true
		default:
			return fail, errors.New("invalid review risk")
		}
		switch observation.Recommendation {
		case "consider_approval":
			if observation.Risk == "unknown" {
				return fail, errors.New("inconsistent review recommendation")
			}
		case "consider_denial", "needs_investigation":
			summary.AdverseAdvice = true
		default:
			return fail, errors.New("invalid review recommendation")
		}
		if firstRisk != "" && firstRisk != observation.Risk {
			summary.RiskDisagreement = true
		}
		firstRisk = observation.Risk
	}
	summary.EscalationRequired = summary.Missing > 0 || summary.RiskDisagreement || summary.ElevatedRisk || summary.AdverseAdvice
	return summary, nil
}

func validGovernanceID(s string) bool {
	return len(s) > 0 && len(s) <= 128 && strings.TrimSpace(s) == s
}
