package coreautofocus_test

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/a11y/coreautofocus"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/a11y/corerules"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/template"
)

// ownedRules are the rules whose functions live in this package. The .expected files are the output of
// `node dist/bin/loadwise.js a11y -p <folder> --json --all-findings` for the same HTML, reduced to these rules and
// formatted as `ruleId | line | column | message | contextualReason | related[line,column]`, sorted.
var ownedRules = map[string]bool{
	"a11y-aria-role-missing-checked": true,
	"a11y-button-missing-name":       true,
	"a11y-clickable-non-interactive": true,
	"a11y-competing-autofocus":       true,
	"a11y-heading-level-skipped":     true,
	"a11y-invalid-id-reference":      true,
	"a11y-media-autoplay":            true,
	"a11y-nested-interactive":        true,
	"a11y-placeholder-link-action":   true,
	"a11y-svg-image-missing-name":    true,
	"a11y-video-captions-review":     true,
}

func describe(finding *rule.Finding) string {
	reason, _ := finding.Get("contextualReason")
	if reason == nil {
		reason = ""
	}
	related := []string{}
	if value, found := finding.Get("related"); found {
		for _, item := range value.([]any) {
			object := item.(*rule.Object)
			line, _ := object.Get("line")
			column, _ := object.Get("column")
			related = append(related, fmt.Sprintf("[%d,%d]", line, column))
		}
	}
	return fmt.Sprintf("%s | %d | %d | %s | %v | [%s]", finding.RuleID(), finding.Line(), finding.Column(),
		finding.String("message"), reason, strings.Join(related, ","))
}

func TestMarkupRulesMatchNode(t *testing.T) {
	for _, name := range []string{"markup_rules_a", "markup_rules_b"} {
		source, err := os.ReadFile(filepath.Join("testdata", name+".html"))
		if err != nil {
			t.Fatal(err)
		}
		expected, err := os.ReadFile(filepath.Join("testdata", name+".expected"))
		if err != nil {
			t.Fatal(err)
		}
		document := template.TemplateDocument("index.html", string(source), template.DialectHTML, nil)
		findings := append(corerules.CheckMarkup(document), coreautofocus.CompetingAutofocusFindings(document)...)
		actual := []string{}
		for _, finding := range findings {
			if ownedRules[finding.RuleID()] {
				actual = append(actual, describe(finding))
			}
		}
		sort.Strings(actual)
		want := strings.Join(strings.Split(strings.TrimSpace(strings.ReplaceAll(string(expected), "\r\n", "\n")), "\n"), "\n")
		if got := strings.Join(actual, "\n"); got != want {
			t.Errorf("%s differs from node.\ngot:\n%s\nwant:\n%s", name, got, want)
		}
	}
}
