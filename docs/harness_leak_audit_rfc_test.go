package docs

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const (
	safeguardsHeading    = "## Proposed safeguards"
	validationHeading    = "## Defensive validation plan"
	acceptanceHeading    = "## Acceptance criteria for a future implementation"
	standaloneAuditEvent = "standalone audit event"
	denialReason         = "denial reason"
)

// preFixUnconditionalRFC is the traceability wording that required every
// denied invocation to link to an exercise record. An invocation with no
// registered exercise has no record that can satisfy that link.
const preFixUnconditionalRFC = `# RFC

## Proposed safeguards

Record denied operations as well as permitted ones.

## Defensive validation plan

- Verify that an operation without an authorization record is denied.

## Acceptance criteria for a future implementation

1. Authorization and scope enforcement have integration tests using synthetic fixtures.
2. Allowed and denied invocations are traceable to an exercise record.
3. Audit evidence is retained, access-controlled, and protected against unauthorized mutation.

## Non-goals
`

var (
	listMarker          = regexp.MustCompile(`^(?:\d+\.\s+|- )`)
	recordExistsPattern = regexp.MustCompile(`(?i)\b(?:when|if)\b((?:\s+\w+){0,4})\s+record exists\b`)
	exerciseLinkVerb    = regexp.MustCompile(`(?i)\b(?:link|links|linked|trace|traced|traceable)\b`)
	invocationWord      = regexp.MustCompile(`(?i)\binvocations?\b`)
	recordWord          = regexp.MustCompile(`(?i)\brecords?\b`)
	deniedWord          = regexp.MustCompile(`(?i)\bdenied\b`)
	numberedItemLine    = regexp.MustCompile(`^\d+\.\s+`)
)

// TestHarnessLeakRFCRecordsUnregisteredDenialWithoutExerciseLink fails while
// acceptance criterion 2 requires every denied invocation to link to an
// exercise record. An unregistered invocation has no such record; its denial
// must be a standalone audit event, and the missing-authorization check must
// verify that event.
func TestHarnessLeakRFCRecordsUnregisteredDenialWithoutExerciseLink(t *testing.T) {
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

// TestHarnessLeakTraceabilityRejectsUnconditionalExerciseLink keeps the
// checker from accepting the previous unconditional exercise link.
func TestHarnessLeakTraceabilityRejectsUnconditionalExerciseLink(t *testing.T) {
	problems := harnessLeakAuditProblems(preFixUnconditionalRFC)
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		"acceptance criterion 2 must require an exercise link when a record exists",
		"unconditionally require an exercise link",
		"acceptance criterion 2 must require a standalone audit event with the denial reason",
		"validation of an operation without an authorization record must verify a standalone audit event with the denial reason",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("pre-fix RFC missing problem %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "safeguards must record denied operations") {
		t.Fatalf("pre-fix safeguards already record denials, but checker reported:\n%s", joined)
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
		problems = append(problems, missingAuthorizationProblems(validation)...)
	}

	criteria, err := markdownSection(rfc, acceptanceHeading)
	if err != nil {
		problems = append(problems, err.Error())
		return problems
	}
	problems = append(problems, acceptanceProblems(criteria)...)
	return problems
}

func missingAuthorizationProblems(validation string) []string {
	var bullets []string
	for _, bullet := range markdownBullets(validation) {
		if strings.Contains(strings.ToLower(bullet), "without an authorization record") {
			bullets = append(bullets, bullet)
		}
	}
	if len(bullets) != 1 {
		return []string{fmt.Sprintf("validation plan must contain one check for an operation without an authorization record, found %d", len(bullets))}
	}
	var problems []string
	if !verifiesStandaloneDenial(bullets[0]) {
		problems = append(problems, "validation of an operation without an authorization record must verify a standalone audit event with the denial reason")
	}
	return problems
}

func acceptanceProblems(criteria string) []string {
	var problems []string
	var criterion2 string
	for _, item := range numberedItems(criteria) {
		if strings.HasPrefix(item, "2.") {
			criterion2 = item
		}
		for _, sentence := range splitSentences(item) {
			if unconditionalExerciseLink(sentence) {
				problems = append(problems, "acceptance criteria unconditionally require an exercise link: "+sentence)
			}
		}
	}
	if criterion2 == "" {
		return append(problems, "missing acceptance criterion 2")
	}
	if !conditionalExerciseLink(criterion2) {
		problems = append(problems, "acceptance criterion 2 must require an exercise link when a record exists")
	}
	if !unregisteredStandaloneDenial(criterion2) {
		problems = append(problems, "acceptance criterion 2 must require a standalone audit event with the denial reason for an invocation with no registered exercise")
	}
	return problems
}

func verifiesStandaloneDenial(text string) bool {
	for _, sentence := range splitSentences(text) {
		lower := strings.ToLower(sentence)
		if !strings.Contains(lower, "verify") || !deniedWord.MatchString(lower) {
			continue
		}
		if describesMissingExercise(lower) && standaloneDenialAudit(lower) {
			return true
		}
	}
	return false
}

func conditionalExerciseLink(text string) bool {
	for _, sentence := range splitSentences(text) {
		lower := strings.ToLower(sentence)
		if requiresExerciseLink(sentence) && recordExistsCondition(sentence) &&
			strings.Contains(lower, "allowed") && strings.Contains(lower, "denied") {
			return true
		}
	}
	return false
}

func unregisteredStandaloneDenial(text string) bool {
	for _, sentence := range splitSentences(text) {
		lower := strings.ToLower(sentence)
		if describesMissingExercise(lower) && standaloneDenialAudit(lower) && deniedWord.MatchString(lower) {
			return true
		}
	}
	return false
}

func unconditionalExerciseLink(sentence string) bool {
	return requiresExerciseLink(sentence) && !recordExistsCondition(sentence)
}

func requiresExerciseLink(sentence string) bool {
	return recordWord.MatchString(sentence) && invocationWord.MatchString(sentence) && exerciseLinkVerb.MatchString(sentence)
}

func recordExistsCondition(sentence string) bool {
	match := recordExistsPattern.FindStringSubmatch(sentence)
	if match == nil {
		return false
	}
	between := strings.ToLower(match[1])
	return !strings.Contains(between, " no") && !strings.Contains(between, " not")
}

func describesMissingExercise(lower string) bool {
	for _, phrase := range []string{
		"unregistered",
		"no registered exercise",
		"no exercise record",
		"without an authorization record",
		"without an exercise record",
		"without a registered exercise",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func standaloneDenialAudit(lower string) bool {
	return strings.Contains(lower, standaloneAuditEvent) && strings.Contains(lower, denialReason)
}

func markdownSection(text, heading string) (string, error) {
	idx := strings.Index(text, heading)
	if idx < 0 || (idx > 0 && text[idx-1] != '\n') {
		return "", fmt.Errorf("missing section %s", heading)
	}
	rest := text[idx+len(heading):]
	rest = strings.TrimPrefix(rest, "\n")
	if next := strings.Index(rest, "\n## "); next >= 0 {
		rest = rest[:next]
	}
	return rest, nil
}

func markdownBullets(section string) []string {
	return markdownItems(section, true)
}

func numberedItems(section string) []string {
	return markdownItems(section, false)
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
		start := strings.HasPrefix(trimmed, "- ")
		if !bullets {
			start = numberedItemLine.MatchString(trimmed)
		}
		if start {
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

func splitSentences(text string) []string {
	text = listMarker.ReplaceAllString(strings.TrimSpace(text), "")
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
