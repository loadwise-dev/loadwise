package collectionsdatastores

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRegExpDispatch(t *testing.T) {
	if err := rule.Verify(); err != nil {
		t.Fatal(err)
	}
	filter := func(expression string) string { return "return ids.filter(id => " + expression + ");" }
	cases := []struct {
		file, setup, body string
		want              int
	}{
		{"construct.ts", "", filter("new RegExp('^trial-', 'i').test(id)"), 1},
		{"call.ts", "", filter("RegExp('^trial-', 'i').test(id)"), 1},
		{"wrapped.ts", "", filter("(RegExp)('x').exec(id)"), 1},
		{"dynamic.ts", "", filter("RegExp(id).test(id)"), 0},
		{"global.ts", "", filter("RegExp('x', 'g').test(id)"), 0},
		{"sticky.ts", "", filter("RegExp('x', 'y').exec(id)"), 0},
		{"optional.ts", "", filter("RegExp?.('x').test(id)"), 0},
		{"shadow.ts", "const RegExp = (pattern: string) => /x/;", filter("RegExp('x').test(id)"), 0},
		{"ambient.ts", "declare function RegExp(pattern: string): RegExp;", filter("RegExp('x').test(id)"), 0},
		{"replace.ts", "declare const custom: RegExpConstructor; globalThis.RegExp = custom;", filter("RegExp('x').test(id)"), 0},
		{"reflect.ts", "const cached = /x/; Reflect.set(globalThis, 'RegExp', () => cached);", filter("RegExp('x').test(id)"), 0},
		{"unrelated.ts", "Reflect.set({}, 'RegExp', () => /x/);", filter("RegExp('x').test(id)"), 1},
		{"shadowReflect.ts", "const Reflect = {set(...args: unknown[]) {}}; Reflect.set(globalThis, 'RegExp', () => /x/);", filter("RegExp('x').test(id)"), 1},
		{"break.ts", "", "for (const id of ids) { RegExp('x').test(id); break; }", 0},
		{"conditional.ts", "", "for (const id of ids) { RegExp('x').test(id); if (!id) break; }", 1},
		{"loop.ts", "", "for (const id of ids) { new RegExp('x').test(id); }", 1},
		{"once.ts", "", "for (let i = 0; i < ids.length; i++) { const found = new RegExp('x').test(ids[i]); break; }", 0},
	}
	files := make(map[string]string)
	for _, sample := range cases {
		files[sample.file] = sample.setup + " export function matches(ids: string[]) { " + sample.body + " }"
	}
	project := testprogram.New(t, files)
	analyzer := rule.AnalyzerFor("performance")
	for _, sample := range cases {
		file := project.File(t, sample.file)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		reports := 0
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == FixedRegExpRuleId {
				reports++
			}
		}
		for _, hook := range []rule.Hook{perf.HookCall, perf.HookNew} {
			for _, entry := range rule.Entries(hook) {
				if !slices.Contains(entry.Rules, FixedRegExpRuleId) || !context.Enabled(entry) {
					continue
				}
				for _, node := range tsx.Preorder(file) {
					if analyzer.Accepts(hook, node) {
						entry.Node(context, node)
					}
				}
			}
		}
		if reports != sample.want {
			t.Errorf("%s got %d reports, want %d", sample.file, reports, sample.want)
		}
	}
}
