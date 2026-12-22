package queryloopsguard_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of the TypeScript taint summary tests.

func firstFunction(t *testing.T, project *testprogram.Project, name string) *ast.Node {
	t.Helper()
	found := testprogram.Find(project.File(t, name), func(node *ast.Node) bool {
		return ast.IsFunctionDeclaration(node) || ast.IsFunctionExpression(node) || ast.IsArrowFunction(node)
	})
	if found == nil {
		t.Fatalf("no function in %s", name)
	}
	return found
}

func callTexts(t *testing.T, project *testprogram.Project, calls []*ast.Node) []string {
	texts := []string{}
	for _, call := range calls {
		texts = append(texts, testprogram.Text(ast.GetSourceFileOfNode(call), call))
	}
	slices.Sort(texts)
	return texts
}

func TestCallSitesKeepSourceOrderAndFollowAliases(t *testing.T) {
	record := "export function record(value: string) { return value; }\nrecord('first');\nrecord('second');"
	consume := "export function consume(value: string) { return value; }"
	for _, test := range []struct {
		name     string
		files    map[string]string
		function string
		calls    []string
	}{
		{"source order", map[string]string{"main.ts": record}, "main.ts", []string{"record('first')", "record('second')"}},
		{"same declaration in another file", map[string]string{"main.ts": record, "separate.ts": record}, "separate.ts",
			[]string{"record('first')", "record('second')"}},
		{"import alias", map[string]string{"main.ts": "import { consume as run } from './consume.js';\nrun('first');", "consume.ts": consume},
			"consume.ts", []string{"run('first')"}},
		{"alias imported by two files", map[string]string{
			"main.ts":    "import { consume as run } from './consume.js';\nrun('first');",
			"consume.ts": consume,
			"other.ts":   "import { consume as run } from './consume.js';\nrun('second');",
		}, "consume.ts", []string{"run('first')", "run('second')"}},
		{"default export and re-export", map[string]string{
			"main.ts":  "import { loadDoc as lookup } from './index.js'; lookup('external');",
			"docs.ts":  "export default function read(value: string) { return value; } read('local');",
			"index.ts": "export { default as loadDoc } from './docs.js';",
		}, "docs.ts", []string{"lookup('external')", "read('local')"}},
	} {
		project := testprogram.New(t, test.files)
		summaries := queryloopsguard.CreateSummaries(project.Program)
		function := firstFunction(t, project, test.function)
		calls := summaries.CallSites(function)
		if got := callTexts(t, project, calls); !slices.Equal(got, test.calls) {
			t.Errorf("%s: %q", test.name, got)
		}
		if !slices.Equal(summaries.CallSites(function), calls) || !summaries.HasNamedCalls(function) {
			t.Errorf("%s: a second lookup differs", test.name)
		}
	}
}

func TestCallSitesOfAnonymousExportsAndLocalAliases(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.ts": "function findRenamed(value: string) { return value; }\nimport loadDoc from './docs.js';\n" +
			"import loadArrow from './arrow.js';\nloadDoc('first');\nloadArrow('first');\nconst lookup = findRenamed;\nlookup('second');",
		"docs.ts":  "export default function (name: string) { return name; }",
		"arrow.ts": "export default (name: string) => name;",
		"read.js":  "module.exports = function (name) { return name; };",
		"route.js": "const read = require('./read');\nread('first');",
	})
	summaries := queryloopsguard.CreateSummaries(project.Program)
	for _, name := range []string{"docs.ts", "arrow.ts", "read.js", "main.ts"} {
		if calls := summaries.CallSites(firstFunction(t, project, name)); len(calls) != 1 {
			t.Errorf("%s: %d call sites", name, len(calls))
		}
	}
}

const helperChain = `const level4 = (value: string) => value;
const level3 = (value: string) => level4(value);
const level2 = (value: string) => level3(value);
const level1 = (value: string) => level2(value);
`

// flowsThrough answers like the engine's evaluation of a returned expression: a call flows when its callee's summary
// does. It counts the evaluations and records the epochs they ran in.
func flowsThrough(summaries queryloopsguard.TaintSummaryEngine, evaluations *int, epochs map[int]bool) func(*ast.Node, int) bool {
	var flows func(*ast.Node, int) bool
	flows = func(expression *ast.Node, _ int) bool {
		*evaluations++
		epochs[summaries.SummaryEpoch()] = true
		if !ast.IsCallExpression(expression) {
			return true
		}
		callee := summaries.LocalCallee(expression)
		return callee != nil && len(summaries.ReturnSummary(callee, "sql", flows)) > 0
	}
	return flows
}

func summaryOfCall(t *testing.T, source string, name string) (queryloopsguard.TaintSummaryEngine, *ast.Node) {
	t.Helper()
	project := testprogram.New(t, map[string]string{"main.ts": source})
	summaries := queryloopsguard.CreateSummaries(project.Program)
	call := testprogram.Find(project.File(t, "main.ts"), func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == name
	})
	return summaries, summaries.LocalCallee(call)
}

func TestSummaryCutByTheDepthLimitIsComputedOncePerDepth(t *testing.T) {
	summaries, level1 := summaryOfCall(t, helperChain+"level1('x');", "level1")
	evaluations := 0
	flows := flowsThrough(summaries, &evaluations, map[int]bool{})
	first := summaries.ReturnSummary(level1, "sql", flows)
	afterFirst := evaluations
	for range 5 {
		if !slices.Equal(summaries.ReturnSummary(level1, "sql", flows), first) || evaluations != afterFirst {
			t.Fatalf("evaluated again: %d then %d", afterFirst, evaluations)
		}
	}
}

func TestSummaryEpochMovesWhenASummaryIsStored(t *testing.T) {
	summaries, level2 := summaryOfCall(t, helperChain+"level2('x');", "level2")
	evaluations, epochs := 0, map[int]bool{}
	flows := flowsThrough(summaries, &evaluations, epochs)
	idle := summaries.SummaryEpoch()
	if got := summaries.ReturnSummary(level2, "sql", flows); !slices.Equal(got, []int{0}) {
		t.Fatalf("summary %v", got)
	}
	stored := summaries.SummaryEpoch()
	// level2, level3 and level4 were each in progress once.
	if len(epochs) != 3 || epochs[idle] || stored == idle {
		t.Errorf("epochs inside %v, idle %d, stored %d", epochs, idle, stored)
	}
	if !slices.Equal(summaries.ReturnSummary(level2, "sql", flows), []int{0}) || summaries.SummaryEpoch() != stored {
		t.Error("a stored summary changed the state")
	}
}

func TestSummaryEpochMovesWhenARecursiveSummaryRevisesItsPlaceholder(t *testing.T) {
	summaries, swap := summaryOfCall(t, `declare const flag: boolean;
function swap(first: string, second: string): string { return flag ? first : swap(second, first); }
swap('fixed', 'x');`, "swap")
	epochByRound := map[int]bool{}
	rounds := 0
	var flows func(*ast.Node, int) bool
	flows = func(_ *ast.Node, parameterIndex int) bool {
		// The first parameter flows directly; the second only through the recursive call's summary.
		if parameterIndex == 0 {
			return true
		}
		placeholder := summaries.ReturnSummary(swap, "sql", flows)
		epochByRound[summaries.SummaryEpoch()] = true
		rounds++
		return slices.Contains(placeholder, 0)
	}
	if got := summaries.ReturnSummary(swap, "sql", flows); !slices.Equal(got, []int{0, 1}) {
		t.Errorf("summary %v", got)
	}
	if rounds != 3 || len(epochByRound) != 3 {
		t.Errorf("%d rounds, %d states", rounds, len(epochByRound))
	}
}

// The names of a file are read once per parsed tree, so a later engine must still see exactly its own program.
func TestCallNamesAreTheSameForEveryEngineOfAScan(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.ts":    "import { consume as run } from './consume.js';\nrun('first');",
		"consume.ts": "export function consume(value: string) { return value; }",
	})
	function := firstFunction(t, project, "consume.ts")
	for engine := range 2 {
		calls := queryloopsguard.CreateSummaries(project.Program).CallSites(function)
		if got := callTexts(t, project, calls); !slices.Equal(got, []string{"run('first')"}) {
			t.Errorf("engine %d: %q", engine, got)
		}
	}
}
