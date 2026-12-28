package checkrun

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

const editorDismissed = `[{"ruleId":"a11y-img-missing-alt","file":"src/card.tsx"}]`

func TestEditorDismissalConfiguredProjectRules(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want int
	}{
		{"configured", []string{"--only", "maint"}, 2},
		{"unselected", []string{"--only", "rel"}, 0},
		{"ignored", []string{"--only", "maint", "--ignore", "project-team--no-legacy"}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{
				"tsconfig.json":            `{"compilerOptions":{"strict":true},"include":["src"]}`,
				"loadwise.config.json":     `{"rulePacks":["team.loadwise-rules.json"]}`,
				"team.loadwise-rules.json": `{"version":1,"namespace":"team","rules":[{"id":"no-legacy","kind":"forbid-static-import","module":"legacy","message":"Use current."}]}`,
				"src/a.ts":                 "// loadwise-reviewed project-team--no-legacy -- already migrated\nexport {};",
				"src/b.ts":                 "import 'legacy';",
				".loadwise/dismissed.json": `[{"ruleId":"project-team--no-legacy","file":"src/a.ts"},{"ruleId":"project-team--no-legacy","file":"src/b.ts"}]`,
			})
			result := runMode(t, root, append(test.args, "--report-unused-dismissals", "--json"))
			var report struct {
				UnusedDismissals []struct{ DismissedRule string }
			}
			if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
				t.Fatal(err, result.Stderr)
			}
			if result.Code == 2 || len(report.UnusedDismissals) != test.want || strings.Contains(result.Stderr, "Unknown rule") {
				t.Fatalf("exit %d, stderr %q, unused %+v", result.Code, result.Stderr, report.UnusedDismissals)
			}
		})
	}
}

func TestEditorDismissalAbortedAudit(t *testing.T) {
	root := writeProject(t, map[string]string{
		"tsconfig.json":                `{"compilerOptions":{"jsx":"preserve"},"include":["src"]}`,
		"src/card.tsx":                 `export const Card=()=> <img src="logo.png"/>;`,
		".loadwise/dismissed.json":     editorDismissed,
		"src/.loadwise/dismissed.json": "{",
	})
	passes := 0
	result := containedRun(t, root, nil, Options{finishing: func(checker string) {
		if checker == "a11y" {
			passes++
			if passes == 2 {
				panic("injected unused pass failure")
			}
		}
	}}, "--only", "a11y", "--json", "--report-unused-dismissals")
	wants(t, result, nil, []string{"Unused dismissals were not checked", "Dismissed 1 finding", "Ignoring this dismissal file"})
}

func TestEditorDismissalNestedUnused(t *testing.T) {
	project := writeProject(t, map[string]string{
		"tsconfig.json": `{"compilerOptions":{"jsx":"preserve"},"include":["src"]}`,
		"src/card.tsx": `// loadwise-reviewed a11y-img-missing-alt
export const Card=()=> <img src="foo.png" alt="Logo"/>;`,
		"src/.loadwise/dismissed.json": `[
			{"ruleId":"swallowed-error","file":"old.ts"},
			{"ruleId":"a11y-img-missing-alt","file":"card.tsx"}
		]`,
	})
	result := runMode(t, project, []string{"--only", "a11y", "--report-unused-dismissals", "--json"})
	var report struct {
		UnusedDismissals []struct {
			File, DismissedRule string
			Line                int
		}
	}
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatal(err, result.Stderr)
	}
	if result.Code != 1 || len(report.UnusedDismissals) != 1 || !strings.Contains(result.Stderr, "needs a reason") {
		t.Fatalf("wanted one unused accessibility entry, exit %d, stderr %q, report %+v", result.Code, result.Stderr, report)
	}
	entry := report.UnusedDismissals[0]
	if entry.File != "src/.loadwise/dismissed.json" || entry.Line != 3 || entry.DismissedRule != "a11y-img-missing-alt" {
		t.Errorf("unexpected location: %+v", entry)
	}
}

func TestEditorDismissal(t *testing.T) {
	for _, test := range []struct {
		name, dismissals, source, notice string
		args                             []string
		code                             int
		wantFinding                      bool
	}{
		{"combined", editorDismissed, "", "Dismissed 1 finding", nil, 0, false},
		{"standalone", editorDismissed, "", "Dismissed 1 finding", nil, 0, false},
		{"contextual", editorDismissed, "", "Dismissed 1 finding", []string{"--all-findings"}, 0, true},
		{"broken", "{", "", "dismissed.json", nil, 1, true},
		{"unused", `[{"ruleId":"a11y-img-missing-alt","file":"src/card.tsx"},{"ruleId":"a11y-img-missing-alt","file":"src/gone.tsx"}]`, "", "Dismissed 1 finding", []string{"--report-unused-dismissals"}, 1, true},
		{"typo", "[]", "// loadwise-reviewed a11y-img-missing-al -- irrelevant\n", `Did you mean "a11y-img-missing-alt"?`, nil, 1, true},
		{"slash", "[]", "// loadwise-reviewed a11y/img-missing-alt -- irrelevant\n", `Unknown rule "a11y/img-missing-alt"`, nil, 1, true},
		{"no reason", "[]", "// loadwise-reviewed a11y-img-missing-alt\n", "needs a reason", nil, 1, true},
		{"string", editorDismissed, "const sample = `\n// loadwise-reviewed typo\n`;\n", "Dismissed 1 finding", nil, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := writeProject(t, map[string]string{
				"tsconfig.json":            `{"compilerOptions":{"strict":true,"jsx":"preserve"},"include":["src"]}`,
				"src/card.tsx":             test.source + `export const Card=()=> <img src="foo.png"/>;`,
				".loadwise/dismissed.json": test.dismissals,
			})
			var result *Result
			if test.name == "standalone" {
				packageRoot, err := filepath.Abs("../../..")
				if err != nil {
					t.Fatal(err)
				}
				t.Chdir(project)
				result, err = RunStandalone(Options{Cwd: project, Argv: []string{"a11y", "--json"}, Getenv: modeEnvironment(t.TempDir()), PackageRoot: packageRoot})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				result = runMode(t, project, append([]string{"--only", "a11y", "--json"}, test.args...))
			}
			if result.Code != test.code || strings.Count(result.Stderr, test.notice) != 1 || !json.Valid([]byte(result.Stdout)) || strings.Contains(result.Stdout, "a11y-img-missing-alt") != test.wantFinding {
				t.Fatalf("exit %d; stderr %q; stdout %.280s", result.Code, result.Stderr, result.Stdout)
			}
			if test.name == "string" && strings.Contains(result.Stderr, "loadwise-reviewed") {
				t.Errorf("warned about text inside a template literal: %s", result.Stderr)
			}
			if test.name == "contextual" && !strings.Contains(result.Stdout, "Dismissed in .loadwise/dismissed.json") {
				t.Error("missing contextual reason")
			}
			if test.name == "unused" && (!strings.Contains(result.Stdout, "src/gone.tsx") || strings.Contains(result.Stdout, "src/card.tsx")) {
				t.Errorf("expected only stale entry, got %.500s", result.Stdout)
			}
		})
	}
}
