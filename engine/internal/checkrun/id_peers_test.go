package checkrun

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestProofOnlyIDsMatchFullReport(t *testing.T) {
	project := writeProject(t, map[string]string{
		"tsconfig.json": `{"compilerOptions":{"target":"ES2022","module":"commonjs"}}`,
		"src/products.ts": `
 type Row = {id: string};
 export function guarded(items: Row[], records: Row[]) {
  return items.map(item => item.id &&
   records.find(row => row.id === item.id)?.id
  );
 }
 export function joined(items: Row[], records: Row[]) {
  return items.map(item => ({ id:
   records.find(row => row.id === item.id)?.id
  }));
 }`,
		"src/requests.ts": `
 import "node:fs";
 export async function read() {
  await fetch("http://localhost:8000/local"); await fetch("https://api.example.org/data");
 }`,
	})
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	env := modeEnvironment(t.TempDir())
	getenv := func(key string) string {
		if key == "LOADWISE_INTERNAL_RUN_HIDDEN_RULES" {
			return ""
		}
		return env(key)
	}
	type finding struct{ RuleID, ID, ContextualReason string }
	collect := func(all bool) map[string][]finding {
		args := []string{"check", "--only", "perf,rel", "--json"}
		if all {
			args = append(args, "--all-findings")
		}
		result, err := Run(Options{Cwd: project, Argv: args, PackageRoot: packageRoot, Getenv: getenv})
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Performance struct{ Findings []finding }
			Reliability struct{ Findings []finding }
		}
		if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
			t.Fatalf("%v: %s", err, result.Stderr)
		}
		byRule := map[string][]finding{}
		for _, item := range append(report.Performance.Findings, report.Reliability.Findings...) {
			byRule[item.RuleID] = append(byRule[item.RuleID], item)
		}
		return byRule
	}
	defaults, full := collect(false), collect(true)
	for _, id := range []string{"array-repeated-find", "http-call-without-timeout"} {
		shown, all := defaults[id], full[id]
		if len(all) != 2 || len(shown) != 1 || shown[0].ID == "" || shown[0].ContextualReason != "" {
			t.Errorf("%s: default=%+v full=%+v", id, shown, all)
			continue
		}
		for _, item := range all {
			if (item.ContextualReason == "") != (item.ID == shown[0].ID) {
				t.Errorf("%s: default=%+v full=%+v", id, shown, all)
			}
		}
	}
}
