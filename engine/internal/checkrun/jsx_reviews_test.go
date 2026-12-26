package checkrun

import (
	"encoding/json"
	"strings"
	"testing"
)

const jsxReviewHint = "Between JSX children, write {/* loadwise-reviewed <rule-id> -- <reason> */} instead."

func TestReviewCommentsInJSX(t *testing.T) {
	const marker = "loadwise-reviewed a11y-img-missing-alt -- drawn by the chart library"
	const image = "    <img src=\"a.png\" />\n"
	for _, test := range []struct {
		name, children string
		unused         int
		hidden         bool
		warning        string
	}{
		{"container", "    {/* " + marker + " */}\n" + image, 0, true, ""},
		{"multi-line container", "    {/*\n      loadwise-reviewed a11y-img-missing-alt --\n      drawn by the chart library\n    */}\n" + image, 0, true, ""},
		{"line comment in a container", "    {\n      // " + marker + "\n    }\n" + image, 0, true, ""},
		{"text that looks like a comment", "    // " + marker + "\n" + image, 0, false, "is JSX text here"},
		{"line comment in the tag", "    <img\n      // " + marker + "\n      src=\"a.png\"\n    />\n", 0, true, ""},
		{"block comment in the tag", "    <img\n      src=\"a.png\"\n      /* " + marker + " */\n    />\n", 0, true, ""},
		{"stale container", "    {/* " + marker + " */}\n    <img src=\"a.png\" alt=\"Sales\" />\n", 1, true, ""},
		{"container without a reason", "    {/* loadwise-reviewed a11y-img-missing-alt */}\n" + image, 0, false, "Use {/* loadwise-reviewed a11y-img-missing-alt -- <reason> */} above"},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := writeProject(t, map[string]string{
				"tsconfig.json": `{"compilerOptions":{"strict":true,"jsx":"preserve"},"include":["src"]}`,
				"src/card.tsx":  "export const Card = () => (\n  <div>\n" + test.children + "  </div>\n);\n",
			})
			result := runMode(t, project, []string{"--only", "a11y", "--report-unused-dismissals", "--json"})
			var report struct {
				Accessibility struct {
					Findings []struct{ RuleID string }
				}
				UnusedDismissals []struct{ DismissedRule string }
			}
			if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
				t.Fatal(err, result.Stderr)
			}
			if hidden := len(report.Accessibility.Findings) == 0; hidden != test.hidden {
				t.Errorf("hidden %v, want %v: %.600s", hidden, test.hidden, result.Stdout)
			}
			if len(report.UnusedDismissals) != test.unused {
				t.Errorf("unused %+v, want %d", report.UnusedDismissals, test.unused)
			}
			if test.warning == "" && strings.Contains(result.Stderr, "loadwise-reviewed") || !strings.Contains(result.Stderr, test.warning) {
				t.Errorf("stderr %q, want %q", result.Stderr, test.warning)
			}
		})
	}
}

func TestFooterNamesTheJSXForm(t *testing.T) {
	for name, test := range map[string]struct {
		source string
		want   bool
	}{
		"between children": {"export const Card = () => (\n  <div>\n    <img src=\"a.png\" />\n  </div>\n);\n", true},
		"in parentheses":   {"export const Card = () => (\n  <img src=\"a.png\" />\n);\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			project := writeProject(t, map[string]string{
				"tsconfig.json": `{"compilerOptions":{"strict":true,"jsx":"preserve"},"include":["src"]}`,
				"src/card.tsx":  test.source,
			})
			result := runMode(t, project, []string{"--only", "a11y"})
			flat := strings.Join(strings.Fields(result.Stdout), " ")
			if !strings.Contains(flat, "a11y-img-missing-alt") || strings.Contains(flat, jsxReviewHint) != test.want {
				t.Errorf("JSX hint shown should be %v:\n%s", test.want, result.Stdout)
			}
		})
	}
}

func TestTemplateReviewCommentsAreChecked(t *testing.T) {
	const image = "  <img src=\"a.png\">\n"
	for name, test := range map[string]struct {
		comment, warning string
		shown            bool
	}{
		"valid":     {"<!-- loadwise-reviewed a11y-img-missing-alt -- decorative -->", "", false},
		"typo":      {"<!-- loadwise-reviewed a11y-img-missing-al -- decorative -->", `Did you mean "a11y-img-missing-alt"?`, true},
		"no reason": {"<!-- loadwise-reviewed a11y-img-missing-alt -->", "Use <!-- loadwise-reviewed a11y-img-missing-alt -- <reason> --> above", true},
	} {
		t.Run(name, func(t *testing.T) {
			project := writeProject(t, map[string]string{
				"package.json": `{"name":"sample","dependencies":{"vue":"3.5.0"}}`,
				"src/Card.vue": "<template>\n  " + test.comment + "\n" + image + "</template>\n",
			})
			result := runMode(t, project, []string{"--only", "a11y"})
			flat := strings.Join(strings.Fields(result.Stdout), " ")
			if strings.Contains(flat, "[a11y-img-missing-alt") != test.shown ||
				strings.Contains(flat, "In Vue and HTML templates, write <!-- loadwise-reviewed <rule-id> -- <reason> --> instead.") != test.shown {
				t.Errorf("shown should be %v:\n%s", test.shown, result.Stdout)
			}
			if test.warning == "" && strings.Contains(result.Stderr, "loadwise-reviewed") || !strings.Contains(result.Stderr, test.warning) {
				t.Errorf("stderr %q, want %q", result.Stderr, test.warning)
			}
		})
	}
}
