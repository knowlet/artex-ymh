package approvalreview

import "testing"

func TestSummarizeGovernance(t *testing.T) {
	const scope = "action-policy-fixture"
	reviewers := []string{"a", "b"}
	obs := func(id, risk string) ReviewObservation { return ReviewObservation{id, scope, risk} }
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
		{"stale scope", []ReviewObservation{{"a", "old", "low"}}, true, true, 0},
		{"invalid risk", []ReviewObservation{obs("a", "safe")}, true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := SummarizeGovernance(scope, reviewers, tc.observations)
			if (err != nil) != tc.wantError || result.EscalationRequired != tc.wantEscalation || result.Missing != tc.missing {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
}

func TestGovernanceRejectsInvalidReviewerSets(t *testing.T) {
	for _, reviewers := range [][]string{nil, {"a", "a"}, {" a"}, make([]string, MaxGovernanceReviewers+1)} {
		result, err := SummarizeGovernance("scope", reviewers, nil)
		if err == nil || !result.EscalationRequired {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	}
}
