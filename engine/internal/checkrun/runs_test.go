package checkrun

import (
	"encoding/json"
	"strings"
	"testing"
)

var fixProject = map[string]string{
	"package.json": `{"name":"p","private":true,"type":"module"}`,
	"tsconfig.json": `{
  "compilerOptions": { "strict": false, "module": "esnext", "moduleResolution": "bundler", "noEmit": true },
  "include": ["src"]
}
`,
	"src/list.ts": `const one = 1;
const two = 2;
const three = 3;
export const sum = one + two + three;
export { one, two, three };
`,
	"src/main.ts": `import { sum } from './list.js';
export function identity(value) {
  return value + sum;
}
`,
}

type reportedFinding struct {
	ID     string `json:"id"`
	RuleID string `json:"ruleId"`
	Fix    *struct {
		Note    string `json:"note"`
		Changes []struct {
			After string `json:"after"`
		} `json:"changes"`
	} `json:"fix"`
}

func maintRunsOf(t *testing.T, project, selection string) []reportedFinding {
	t.Helper()
	result := runMode(t, project, []string{"--runs", "--json", "--only", "maint", "--fix-selection", selection})
	var report runsReport
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil || len(report.Runs) != 1 {
		t.Fatalf("runs %q, stderr %q: %v", result.Stdout, result.Stderr, err)
	}
	var child struct {
		Findings []reportedFinding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(report.Runs[0].Stdout), &child); err != nil {
		t.Fatal(err)
	}
	return child.Findings
}

func findingsOfRule(findings []reportedFinding, rule string) []reportedFinding {
	var matched []reportedFinding
	for _, finding := range findings {
		if finding.RuleID == rule {
			matched = append(matched, finding)
		}
	}
	return matched
}

func TestFixSelectionBuildsTheEditsOfAFix(t *testing.T) {
	project := writeProject(t, fixProject)
	all := maintRunsOf(t, project, "all")

	strict := findingsOfRule(all, "tsconfig-strict-disabled")
	if len(strict) != 1 || strict[0].Fix == nil || !strings.HasPrefix(strict[0].Fix.Note, "Typecheck with TypeScript ") ||
		!strings.Contains(strict[0].Fix.Note, "0 before, 1 after.\nExample diagnostic codes include TS7006.") {
		t.Fatalf("strictness preview %+v", strict)
	}
	exports := findingsOfRule(all, "unused-export")
	if len(exports) != 3 || exports[0].Fix == nil {
		t.Fatalf("unused exports %+v", exports)
	}
	// An export that runs is approved by id, so "all" keeps its edit to itself.
	if after := exports[0].Fix.Changes[0].After; after != "export { two, three };" {
		t.Errorf("unshared edit %q", after)
	}

	chosen := maintRunsOf(t, project, exports[0].ID+","+exports[2].ID)
	shared := findingsOfRule(chosen, "unused-export")
	for index, want := range []string{"export { two };", "export { one, three };", "export { two };"} {
		if after := shared[index].Fix.Changes[0].After; after != want {
			t.Errorf("edit of export %d is %q, want %q", index, after, want)
		}
	}
}

func TestCheckWithoutFixSelectionBuildsNoPreview(t *testing.T) {
	project := writeProject(t, fixProject)
	result := runMode(t, project, []string{"--json", "--only", "maint"})
	if strings.Contains(result.Stdout, "Typecheck with TypeScript") {
		t.Errorf("an ordinary check previewed strictness: %s", result.Stdout)
	}
}

func TestInternalFlagsNeedJSON(t *testing.T) {
	project := writeProject(t, fixProject)
	for _, args := range [][]string{{"--fix-selection", "all"}, {"--fix-selection=all"}} {
		result := runMode(t, project, args)
		if result.Code != invalidInputCode || result.Stderr != "--fix-selection is only valid with --json and without --fix.\n" {
			t.Errorf("%v: code %d, stderr %q", args, result.Code, result.Stderr)
		}
	}
	if result := runMode(t, project, []string{"--runs"}); result.Stderr != "--runs is only valid with --json.\n" {
		t.Errorf("--runs: %q", result.Stderr)
	}
}

func TestRunsFactsNameTheSourcesAFixWouldMiss(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json":                         `{"name":"root","private":true,"workspaces":["packages/*"]}`,
		"packages/open/package.json":           `{"name":"open"}`,
		"packages/open/tsconfig.json":          `{"compilerOptions":{"noEmit":true},"include":["index.ts"]}`,
		"packages/open/index.ts":               "export const open = 1;\n",
		"packages/closed/package.json":         `{"name":"closed"}`,
		"packages/closed/nested/tsconfig.json": `{"include":["index.ts"]}`,
		"packages/closed/nested/index.ts":      "export const closed = 1;\n",
	})
	result := runMode(t, project, []string{"--runs", "--json", "--fix-selection", "all"})
	var report runsReport
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%q, stderr %q: %v", result.Stdout, result.Stderr, err)
	}
	facts := report.Facts
	if facts.ProjectConfig != "" || strings.Join(facts.UncheckedWorkspaces, ",") != "closed" || facts.ReadOnlyProjects {
		t.Errorf("facts %+v", facts)
	}
}
