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
	validationHeading = "## Defensive validation plan"
	acceptanceHeading = "## Acceptance criteria for a future implementation"
)

// conflictingAuthorizationRFC denies an operation that lacks an authorization
// record by a standalone audit event, while also linking every denial to an
// exercise record whenever one exists. A registered exercise does not supply
// that authorization record for every operation.
const conflictingAuthorizationRFC = `# RFC

## Defensive validation plan

- Verify that an operation without an authorization record is denied and that its standalone audit event records the denial reason.

## Acceptance criteria for a future implementation

1. Authorization and scope enforcement have integration tests using synthetic fixtures.
2. When an exercise record exists, allowed and denied invocations link to that record. An invocation with no registered exercise is denied and produces a standalone audit event that records the denial reason.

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
	problems := harnessLeakAuditProblems(conflictingAuthorizationRFC)
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		"validation: a missing authorization record denies the operation and does not by itself require a standalone audit event",
		"validation: a denial with no registered exercise must be a standalone audit event with the denial reason",
		"validation: when an exercise record exists, the denial links to that record and records the denial reason",
		"criterion 2: a missing authorization record denies the operation and does not by itself require a standalone audit event",
		"criterion 2: when an exercise record exists, the denial links to that record and records the denial reason",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("conflicting RFC missing problem %q:\n%s", want, joined)
		}
	}
}

func harnessLeakAuditProblems(rfc string) []string {
	var problems []string
	validation, err := markdownSection(rfc, validationHeading)
	if err != nil {
		problems = append(problems, err.Error())
	} else {
		problems = append(problems, statementProblems(bulletText(validation), "validation")...)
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
	return append(problems, statementProblems(criterion2, "criterion 2")...)
}

func statementProblems(text, where string) []string {
	sentences := splitSentences(text)
	var problems []string
	if !hasAll(sentences, "without an authorization record", "denied") || hasAll(sentences, "without an authorization record", "standalone audit event") {
		problems = append(problems, where+": a missing authorization record denies the operation and does not by itself require a standalone audit event")
	}
	if !hasAll(sentences, "no registered exercise", "standalone audit event", "denial reason") {
		problems = append(problems, where+": a denial with no registered exercise must be a standalone audit event with the denial reason")
	}
	if !hasAll(sentences, "exercise record exists", "denial links", "denial reason") {
		problems = append(problems, where+": when an exercise record exists, the denial links to that record and records the denial reason")
	}
	return problems
}

func bulletText(validation string) string {
	for _, bullet := range markdownItems(validation, true) {
		if strings.Contains(strings.ToLower(bullet), "without an authorization record") {
			return bullet
		}
	}
	return ""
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
	if !strings.Contains(lower, "exercise record") {
		return false
	}
	if strings.Contains(lower, "exercise record exists") || strings.Contains(lower, "no registered exercise") {
		return false
	}
	return strings.Contains(lower, "link") || strings.Contains(lower, "trace")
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
