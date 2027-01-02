package explain

import (
	"regexp"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
)

func TestEveryRegisteredRuleIsExplained(t *testing.T) {
	title := regexp.MustCompile(`^\S+ \(\w+, default impact (low|medium|high|critical)\)\n.+`)
	for _, pillar := range data.Get().Rules.PillarOrder {
		for _, rule := range data.ImpactOrder(pillar) {
			output, err := explainRule(rule)
			if err != nil || !title.MatchString(output) || !strings.HasPrefix(output, rule+" (") || strings.HasSuffix(output, "\n\n") {
				t.Errorf("%s: %v\n%s", rule, err, output)
			}
		}
	}
}

func TestExplainedRules(t *testing.T) {
	cases := []struct {
		rule            string
		contains, lacks []string
	}{
		{"a11y-img-missing-alt", []string{"// loadwise-reviewed a11y-img-missing-alt -- <reason>",
			"{/* loadwise-reviewed a11y-img-missing-alt -- <reason> */}", `"rules": {"a11y-img-missing-alt": "off"}`,
			"Example change"}, nil},
		{"array-repeated-membership", []string{"new Set", "\nDocumentation: https://", "/array-repeated-membership\n"}, nil},
		{"pg-sequential-scan", nil, []string{"loadwise-reviewed", "loadwise.config"}},
		{"pg-transaction-on-pool", nil, []string{"loadwise-reviewed"}},
		{"file-placement", nil, []string{"loadwise-reviewed"}},
		{"python-copy-growing-list", []string{"append"}, []string{"loadwise-reviewed"}},
		{"kotlin-run-blocking-in-suspend", []string{"suspend fun loadName()", "Call suspending APIs directly"}, []string{"loadwise-reviewed"}},
		{"go-string-concat-in-loop", []string{"strings.Builder", `"rules": {"go-string-concat-in-loop": "off"}`}, []string{"loadwise-reviewed"}},
		{"csharp-ef-from-sql-raw", []string{"FromSqlInterpolated", "Review before changing",
			`"rules": {"csharp-ef-from-sql-raw": "off"}`}, []string{"loadwise-reviewed"}},
	}
	for _, check := range cases {
		output, err := explainRule(check.rule)
		if err != nil {
			t.Errorf("%s: %v", check.rule, err)
		}
		for _, part := range check.contains {
			if !strings.Contains(output, part) {
				t.Errorf("%s lacks %q\n%s", check.rule, part, output)
			}
		}
		for _, part := range check.lacks {
			if strings.Contains(output, part) {
				t.Errorf("%s has %q\n%s", check.rule, part, output)
			}
		}
	}
}

func TestExplainCommandLine(t *testing.T) {
	cases := []struct {
		args   []string
		stdout string
		failed string
	}{
		{[]string{"--help"}, `^Usage: loadwise explain <rule-id>\n`, ""},
		{[]string{"--list", "--checker", "rel", "--search", "PostgreSQL"}, `(?s)migration-index-not-concurrent \(Reliability.*\n.*\n`, ""},
		{[]string{"--list", "--checker", "performance", "--search", "array-repeated-membership"},
			`^array-repeated-membership \(Performance, default impact \w+\)\n$`, ""},
		{[]string{"--list", "--search", "unregistered-audit-example"}, `^No matching rules\.\n$`, ""},
		{[]string{"--list", "--checker", "unknown-checker"}, "", `^Invalid checker "unknown-checker"`},
		{nil, "", `^Usage:`},
		{[]string{"one", "two"}, "", `^Usage:`},
		{[]string{"constructor"}, "", `^Unknown rule "constructor"`},
		{[]string{"array-repeated-membershp"}, "", `Did you mean "array-repeated-membership"\?.*explain --list --search <keyword>`},
		{[]string{"zzzzzzzzzzzz"}, "", `^Unknown rule "zzzzzzzzzzzz"\. Use the rule name.*--search`},
		{[]string{"--list=false"}, "", `^Option '--list' does not take an argument`},
		{[]string{"--help=value"}, "", `^Option '-h, --help' does not take an argument`},
	}
	for _, check := range cases {
		stdout, err := Run(check.args)
		switch {
		case check.failed != "":
			if err == nil || !regexp.MustCompile(check.failed).MatchString(err.Error()) {
				t.Errorf("%q: error %v, want %s", check.args, err, check.failed)
			}
		case err != nil || !regexp.MustCompile(check.stdout).MatchString(stdout):
			t.Errorf("%q: %v\n%s", check.args, err, stdout)
		}
	}
}
