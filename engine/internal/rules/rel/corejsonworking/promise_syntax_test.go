package corejsonworking

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestPromiseUsageSyntax(t *testing.T) {
	const file = "service.ts"
	for _, test := range []struct {
		name, source, wantRule     string
		filterOnly, skipPredicates bool
	}{
		{"escaped member", `const kept = [1].f\u0069lter(async () => false)`, asyncArrayPredicateRule, true, false},
		{"computed key", `const kept = [1]["f\x69lter"](async () => false)`, asyncArrayPredicateRule, true, false},
		{"template key", "const kept = [1][`filter`](async () => false)", asyncArrayPredicateRule, true, false},
		{"typed predicate", `declare function keep(): Promise<boolean>; [1].some(keep)`, asyncArrayPredicateRule, false, false},
		{"sync predicate", `const kept = [1].filter(() => false)`, "", true, false},
		{"escaped constructor", `new Pr\u006fmise(async () => { throw 1 })`, asyncExecutorRule, true, true},
		{"executor only", `new Promise(async () => { throw 1 })`, asyncExecutorRule, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{file: test.source})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
			context.Scan.ProofOnlyRules = map[string]bool{asyncArrayPredicateRule: test.filterOnly}
			context.Scan.SkipRules = map[string]bool{asyncArrayPredicateRule: test.skipPredicates}
			findings := CheckPromiseUsage(context, file, true)
			if test.wantRule == "" && len(findings) == 0 {
				return
			}
			if len(findings) != 1 || findings[0].RuleID() != test.wantRule {
				t.Fatalf("got %v, want %q", findings, test.wantRule)
			}
		})
	}
}

// Use the same file workload on the baseline and candidate. Include a file
// that still requires the full traversal to measure the cost of the text gate.
func BenchmarkPromiseUsageSyntax(b *testing.B) {
	const file = "service.ts"
	const prelude = "declare function save(value: number, time: Date): void;\n"
	for _, sample := range []struct{ name, suffix string }{
		{"unrelated", ""},
		{"syncFilter", "const kept = [1].filter(value => value > 0)"},
		{"asyncFilter", "const kept = [1].filter(async value => value > 0)"},
		{"executor", "new Promise(async () => { throw 1 })"},
	} {
		b.Run(sample.name, func(b *testing.B) {
			source := prelude + strings.Repeat("save(1, new Date());\n", 150) + sample.suffix
			project := testprogram.New(b, map[string]string{file: source})
			tree := project.File(b, file)
			project.Engine.Scan.ProofOnlyRules = map[string]bool{asyncArrayPredicateRule: true, asyncExecutorRule: true}
			CheckPromiseUsage(rule.NewContext(project.Engine.Scan, project.Engine, tree, "rel"), file, true)
			b.ReportAllocs()
			for b.Loop() {
				context := rule.NewContext(project.Engine.Scan, project.Engine, tree, "rel")
				CheckPromiseUsage(context, file, true)
			}
		})
	}
}
