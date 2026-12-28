package checkrun

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// A changed-only scan keeps the declarations of unchanged files that give the changed one its types.
func TestChangedScansKeepAmbientRootsAndModuleAugmentations(t *testing.T) {
	const source = `import type { Directory } from './model';
export function visibleNames(orders: Orders, customers: Directory["customers"], request: UserRequest) {
  const allowed = request.body.allowed;
  const visible = orders.filter(order => allowed.includes(order.customerId));
  return visible.map(order => customers.find(customer => customer.id === order.customerId)?.name);
}`
	project := writeProject(t, map[string]string{
		"tsconfig.json": `{"compilerOptions":{"target":"ES2022","module":"CommonJS","types":[]},` +
			`"files":["route.ts","other.ts","env.d.ts","model-augmentation.d.cts","request.d.mts"]}`,
		"env.d.ts":         "/// <reference path=\"./types/order.d.ts\" />\ntype Orders = Order[];",
		"types/order.d.ts": "interface Order { customerId: number; }",
		"request.d.mts":    "export {}; declare global { type UserRequest = { body: { allowed: number[] } }; }",
		"model.ts":         "export interface Directory {}",
		"model-augmentation.d.cts": "import './model'; declare module './model' " +
			"{ interface Directory { customers: { id: number; name: string }[]; } }",
		"route.ts": "export {};",
		"other.ts": source,
	})
	git := func(arguments ...string) {
		command := exec.Command("git", append([]string{"-C", project, "-c", "core.autocrlf=false", "-c", "core.hooksPath=",
			"-c", "user.name=test", "-c", "user.email=test@example.invalid"}, arguments...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", arguments, err, output)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "baseline", "--no-gpg-sign")
	if err := os.WriteFile(filepath.Join(project, "route.ts"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "route.ts")

	for _, scope := range [][]string{{"--staged"}, {"--changed-since", "HEAD"}} {
		result := runMode(t, project, append([]string{"--only", "perf", "--json", "--all-findings"}, scope...))
		var report struct {
			Performance struct {
				Findings []struct {
					File, RuleID string
					Line         int
				}
			}
		}
		if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
			t.Fatalf("%v: %s%s", err, result.Stdout, result.Stderr)
		}
		got := []string{}
		for _, finding := range report.Performance.Findings {
			got = append(got, fmt.Sprintf("%s %s %d", finding.File, finding.RuleID, finding.Line))
		}
		slices.Sort(got)
		if want := []string{"route.ts array-repeated-find 5", "route.ts array-repeated-membership 4"}; !slices.Equal(got, want) {
			t.Errorf("%v: findings = %v, want %v", scope, got, want)
		}
	}
}
