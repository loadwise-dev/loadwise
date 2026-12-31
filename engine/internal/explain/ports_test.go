package explain

import (
	"regexp"
	"strings"
	"testing"
)

// Cases of test/shared/explain.test.ts and test/accessibility/wcag-criteria.test.ts.
func TestExplainedExamplesAndCriteria(t *testing.T) {
	for rule, expected := range map[string]string{
		"php-eloquent-query-in-loop":       `Order::query`,
		"ruby-active-record-query-in-loop": `Order\.where`,
		"python-bare-except":               `except ValueError:`,
		"orm-load-then-save": `User\.update\([^,]+,\s*\{\s*where:\s*\{\s*\[Op\.and\]:\s*\[\s*` +
			`\{\s*\[User\.primaryKeyAttribute\]: id\s*\},\s*changed\s*\]\s*\}\s*\}\s*\)`,
		"a11y-img-missing-alt": `(?m)^WCAG 2\.2: 1\.1\.1$`,
	} {
		output, err := explainRule(rule)
		if err != nil || !regexp.MustCompile(expected).MatchString(output) {
			t.Errorf("%s: %v\n%s", rule, err, output)
		}
	}
	if output, err := explainRule("a11y-button-missing-type"); err != nil || strings.Contains(output, "WCAG") {
		t.Errorf("a rule without criteria: %v\n%s", err, output)
	}
}
