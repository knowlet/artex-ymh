package docs

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	safeguardsHeading = "## Proposed safeguards"
	validationHeading = "## Defensive validation plan"
	acceptanceHeading = "## Acceptance criteria for a future implementation"
)

// conflictingAuthorizationRFC attaches the standalone audit event to a missing
// authorization record. That record is not the same thing as exercise registration.
const conflictingAuthorizationRFC = `# RFC

## Proposed safeguards

Record denied operations as well as permitted ones.

## Defensive validation plan

- Verify that an operation without an authorization record is denied and that its standalone audit event records the denial reason.

## Acceptance criteria for a future implementation

1. Authorization and scope enforcement have integration tests using synthetic fixtures.
2. When an exercise record exists, allowed and denied invocations link to that record. An invocation with no registered exercise is denied and produces a standalone audit event that records the denial reason.

## Non-goals
`

// unregisteredMayProceedRFC records an unregistered denial only after the
// invocation has already been denied, and it never links a permitted
// invocation to the exercise record.
const unregisteredMayProceedRFC = `# RFC

## Proposed safeguards

Record denied operations as well as permitted ones.

## Defensive validation plan

- Run an authorized exercise and verify that a permitted operation and its audit event can be correlated end to end.
- Verify that an operation without an authorization record is denied. Verify that a denial with no registered exercise is recorded as a standalone audit event with the denial reason. Verify that, when an exercise record exists, the denial links to that record and records the denial reason.

## Acceptance criteria for a future implementation

2. An operation without an authorization record is denied. A denial with no registered exercise is recorded as a standalone audit event with the denial reason. When an exercise record exists, the denial links to that record and records the denial reason.

## Non-goals
`

// reversedExerciseConditionRFC keeps the denial-link words but states them
// for the case where no exercise record exists.
const reversedExerciseConditionRFC = `# RFC

## Proposed safeguards

Record denied operations as well as permitted ones.

## Defensive validation plan

- Verify that an operation without an authorization record is denied. Verify that every invocation with no registered exercise is denied, including when an authorization record exists, and produces a standalone audit event with the denial reason. Verify that, when no exercise record exists, the denial links to that record and records the denial reason.
- Run an authorized exercise and verify that a permitted operation links to its exercise record.

## Acceptance criteria for a future implementation

2. An operation without an authorization record is denied. Every invocation with no registered exercise is denied, including when an authorization record exists, and produces a standalone audit event with the denial reason. When no exercise record exists, the denial links to that record and records the denial reason. A permitted invocation links to its exercise record.

## Non-goals
`

// laterBulletContradictsRFC appends a second authorization bullet that again
// requires a standalone audit event for a missing authorization record.
const laterBulletContradictsRFC = `# RFC

## Proposed safeguards

Record denied operations as well as permitted ones.

## Defensive validation plan

- Verify that an operation without an authorization record is denied. Verify that every invocation with no registered exercise is denied, including when an authorization record exists, and produces a standalone audit event with the denial reason. Verify that, when an exercise record exists, the denial links to that record and records the denial reason.
- Run an authorized exercise and verify that a permitted operation links to its exercise record.
- Verify that an operation without an authorization record is denied and that its standalone audit event records the denial reason.

## Acceptance criteria for a future implementation

2. An operation without an authorization record is denied. Every invocation with no registered exercise is denied, including when an authorization record exists, and produces a standalone audit event with the denial reason. When an exercise record exists, the denial links to that record and records the denial reason. A permitted invocation links to its exercise record.

## Non-goals
`

func TestHarnessLeakRFCSeparatesAuthorizationFromExerciseRegistration(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test file")
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(file), "harness-leak-audit-rfc.md"))
	if err != nil {
		t.Fatal(err)
	}
	problems := harnessLeakAuditProblems(string(raw))
	if len(problems) > 0 {
		t.Fatalf("harness-leak audit RFC:\n%s", strings.Join(problems, "\n"))
	}
}

func TestHarnessLeakRFCRejectsStandaloneDenialForMissingAuthorization(t *testing.T) {
	assertProblems(t, conflictingAuthorizationRFC,
		"validation: a missing authorization record denies the operation and does not by itself require a standalone audit event",
		"criterion 2: every invocation with no registered exercise is denied, including when an authorization record exists, and produces a standalone audit event with the denial reason",
		"criterion 2: when an exercise record exists, the denial links to that record and records the denial reason",
		"criterion 2: a permitted invocation links to its exercise record",
	)
}

func TestHarnessLeakRFCRejectsAllowedUnregisteredInvocation(t *testing.T) {
	assertProblems(t, unregisteredMayProceedRFC,
		"validation: every invocation with no registered exercise is denied, including when an authorization record exists, and produces a standalone audit event with the denial reason",
		"validation: a permitted invocation links to its exercise record",
		"criterion 2: every invocation with no registered exercise is denied, including when an authorization record exists, and produces a standalone audit event with the denial reason",
		"criterion 2: a permitted invocation links to its exercise record",
	)
}

func TestHarnessLeakRFCRejectsNegativeExerciseRecordCondition(t *testing.T) {
	assertProblems(t, reversedExerciseConditionRFC,
		"validation: when an exercise record exists, the denial links to that record and records the denial reason",
		"criterion 2: when an exercise record exists, the denial links to that record and records the denial reason",
		"acceptance criteria link to an exercise record without requiring that the record exists",
	)
}

func TestHarnessLeakRFCRejectsLaterConflictingBullet(t *testing.T) {
	assertProblems(t, laterBulletContradictsRFC,
		"validation: a missing authorization record denies the operation and does not by itself require a standalone audit event",
	)
}

func TestHarnessLeakRFCReadsDeniedOperationSafeguards(t *testing.T) {
	problems := harnessLeakAuditProblems(strings.Replace(unregisteredMayProceedRFC, "Record denied operations as well as permitted ones.", "Keep audit records.", 1))
	if !strings.Contains(strings.Join(problems, "\n"), "safeguards must record denied operations") {
		t.Fatalf("safeguards were not checked:\n%s", strings.Join(problems, "\n"))
	}
}

func assertProblems(t *testing.T, rfc string, wants ...string) {
	t.Helper()
	joined := strings.Join(harnessLeakAuditProblems(rfc), "\n")
	for _, want := range wants {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing problem %q:\n%s", want, joined)
		}
	}
}

func harnessLeakAuditProblems(rfc string) []string {
	var problems []string
	safeguards, err := markdownSection(rfc, safeguardsHeading)
	if err != nil {
		problems = append(problems, err.Error())
	} else if !strings.Contains(strings.ToLower(safeguards), "record denied operations") {
		problems = append(problems, "safeguards must record denied operations")
	}
	validation, err := markdownSection(rfc, validationHeading)
	if err != nil {
		problems = append(problems, err.Error())
	} else {
		problems = append(problems, validationProblems(validation)...)
	}
	criteria, err := markdownSection(rfc, acceptanceHeading)
	if err != nil {
		return append(problems, err.Error())
	}
	var criterion2 string
	for _, item := range markdownItems(criteria, false) {
		if strings.HasPrefix(item, "2.") {
			criterion2 = item
		}
		for _, sentence := range splitSentences(item) {
			if unconditionalExerciseLink(sentence) {
				problems = append(problems, "acceptance criteria link to an exercise record without requiring that the record exists: "+sentence)
			}
		}
	}
	if criterion2 == "" {
		return append(problems, "missing acceptance criterion 2")
	}
	return append(problems, traceabilityProblems(splitSentences(criterion2), "criterion 2")...)
}

func validationProblems(validation string) []string {
	var problems []string
	var sawAuth, sawUnregistered, sawDenialLink, sawPermitted bool
	for _, bullet := range markdownItems(validation, true) {
		sentences := splitSentences(bullet)
		lower := strings.ToLower(bullet)
		if strings.Contains(lower, "without an authorization record") {
			sawAuth = true
			problems = append(problems, missingAuthProblems(sentences, "validation")...)
		}
		if strings.Contains(lower, "no registered exercise") {
			sawUnregistered = true
			problems = append(problems, unregisteredProblems(sentences, "validation")...)
		}
		if strings.Contains(lower, "exercise record exists") {
			sawDenialLink = true
			problems = append(problems, denialLinkProblems(sentences, "validation")...)
		}
		if strings.Contains(lower, "permitted") {
			sawPermitted = true
			problems = append(problems, permittedLinkProblems(sentences, "validation")...)
		}
	}
	if !sawAuth {
		problems = append(problems, missingAuthProblems(nil, "validation")...)
	}
	if !sawUnregistered {
		problems = append(problems, unregisteredProblems(nil, "validation")...)
	}
	if !sawDenialLink {
		problems = append(problems, denialLinkProblems(nil, "validation")...)
	}
	if !sawPermitted {
		problems = append(problems, permittedLinkProblems(nil, "validation")...)
	}
	return problems
}

func traceabilityProblems(sentences []string, where string) []string {
	var problems []string
	problems = append(problems, missingAuthProblems(sentences, where)...)
	problems = append(problems, unregisteredProblems(sentences, where)...)
	problems = append(problems, denialLinkProblems(sentences, where)...)
	problems = append(problems, permittedLinkProblems(sentences, where)...)
	return problems
}

func missingAuthProblems(sentences []string, where string) []string {
	if !hasAll(sentences, "without an authorization record", "denied") || hasAll(sentences, "without an authorization record", "standalone audit event") {
		return []string{where + ": a missing authorization record denies the operation and does not by itself require a standalone audit event"}
	}
	return nil
}

func unregisteredProblems(sentences []string, where string) []string {
	if !hasAll(sentences, "no registered exercise", "denied", "including when an authorization record exists", "standalone audit event", "denial reason") {
		return []string{where + ": every invocation with no registered exercise is denied, including when an authorization record exists, and produces a standalone audit event with the denial reason"}
	}
	return nil
}

func denialLinkProblems(sentences []string, where string) []string {
	if !hasAll(sentences, "when an exercise record exists", "denial links", "denial reason") {
		return []string{where + ": when an exercise record exists, the denial links to that record and records the denial reason"}
	}
	return nil
}

func permittedLinkProblems(sentences []string, where string) []string {
	if !hasAll(sentences, "permitted", "links", "exercise record") {
		return []string{where + ": a permitted invocation links to its exercise record"}
	}
	return nil
}

func hasAll(sentences []string, phrases ...string) bool {
	for _, sentence := range sentences {
		if containsAll(sentence, phrases...) {
			return true
		}
	}
	return false
}

func containsAll(sentence string, phrases ...string) bool {
	lower := strings.ToLower(sentence)
	for _, phrase := range phrases {
		if !strings.Contains(lower, phrase) {
			return false
		}
	}
	return true
}

func unconditionalExerciseLink(sentence string) bool {
	lower := strings.ToLower(sentence)
	if !strings.Contains(lower, "exercise record") || (!strings.Contains(lower, "link") && !strings.Contains(lower, "trace")) {
		return false
	}
	if strings.Contains(lower, "when an exercise record exists") {
		return false
	}
	if strings.Contains(lower, "permitted") && strings.Contains(lower, "links") {
		return false
	}
	return true
}

func markdownSection(text, heading string) (string, error) {
	idx := strings.Index(text, heading)
	if idx < 0 || (idx > 0 && text[idx-1] != '\n') {
		return "", fmt.Errorf("missing section %s", heading)
	}
	rest := strings.TrimPrefix(text[idx+len(heading):], "\n")
	if next := strings.Index(rest, "\n## "); next >= 0 {
		rest = rest[:next]
	}
	return rest, nil
}

func markdownItems(section string, bullets bool) []string {
	var items []string
	var current strings.Builder
	flush := func() {
		if current.Len() == 0 {
			return
		}
		items = append(items, strings.TrimSpace(current.String()))
		current.Reset()
	}
	for _, line := range strings.Split(section, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flush()
			continue
		}
		if itemStart(trimmed, bullets) {
			flush()
			current.WriteString(trimmed)
			continue
		}
		if current.Len() > 0 {
			current.WriteByte(' ')
			current.WriteString(trimmed)
		}
	}
	flush()
	return items
}

func itemStart(line string, bullets bool) bool {
	if bullets {
		return strings.HasPrefix(line, "- ")
	}
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	return i > 0 && strings.HasPrefix(line[i:], ". ")
}

func splitSentences(text string) []string {
	text = strings.TrimSpace(text)
	text = strings.TrimPrefix(text, "- ")
	if i := strings.Index(text, ". "); i > 0 && i < 4 && text[0] >= '0' && text[0] <= '9' {
		text = text[i+2:]
	}
	var sentences []string
	var current strings.Builder
	for _, r := range text {
		current.WriteRune(r)
		if r != '.' && r != '!' && r != '?' {
			continue
		}
		if sentence := strings.TrimSpace(current.String()); sentence != "" {
			sentences = append(sentences, sentence)
		}
		current.Reset()
	}
	if sentence := strings.TrimSpace(current.String()); sentence != "" {
		sentences = append(sentences, sentence)
	}
	return sentences
}
