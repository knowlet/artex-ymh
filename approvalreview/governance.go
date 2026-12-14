package approvalreview

import (
	"errors"
	"strings"
)

const MaxGovernanceReviewers = 8

// ReviewObservation contains only advisory metadata. The caller must derive
// ReviewerID and Scope from trusted, authenticated review records, not model
// output. Scope identifies the immutable action and effective policy snapshot
// independently of the reviewer/profile-specific advisory fingerprint.
type ReviewObservation struct {
	ReviewerID string
	Scope      string
	Risk       string
}

// GovernanceSummary is for human review only. It cannot authorize an action.
type GovernanceSummary struct {
	Received           int
	Missing            int
	EscalationRequired bool
}

// SummarizeGovernance conservatively aggregates independent advisory records.
// It never dispatches agents, executes tools, or grants approval. An invalid
// input returns an error AND an escalation-required summary.
func SummarizeGovernance(scope string, reviewers []string, observations []ReviewObservation) (GovernanceSummary, error) {
	fail := GovernanceSummary{EscalationRequired: true}
	if !validGovernanceID(scope) || len(reviewers) == 0 || len(reviewers) > MaxGovernanceReviewers || len(observations) > len(reviewers) {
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
	summary.EscalationRequired = summary.Missing > 0
	firstRisk := ""
	for _, observation := range observations {
		if observation.Scope != scope || !expected[observation.ReviewerID] {
			return fail, errors.New("unexpected, duplicate or stale review")
		}
		delete(expected, observation.ReviewerID)
		switch observation.Risk {
		case "low", "medium":
		case "high", "critical", "unknown":
			summary.EscalationRequired = true
		default:
			return fail, errors.New("invalid review risk")
		}
		if firstRisk != "" && firstRisk != observation.Risk {
			summary.EscalationRequired = true
		}
		firstRisk = observation.Risk
	}
	return summary, nil
}

func validGovernanceID(s string) bool {
	return len(s) > 0 && len(s) <= 128 && strings.TrimSpace(s) == s
}
