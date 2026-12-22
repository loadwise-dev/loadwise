package seccore_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Cases of the TypeScript dismissal tests.
func contextOf(t *testing.T, name string, source string) (*rule.Context, *seccore.FileContext) {
	t.Helper()
	project := testprogram.New(t, map[string]string{name: source, "package.json": "{}"})
	context := rule.NewContext(&rule.Scan{CurrentDirectory: testprogram.Root, FS: project.FS},
		&rule.Program{TS: project.Program, Checker: project.Checker, FS: project.FS}, project.File(t, name), "sec")
	return context, seccore.CreateFileContext(context)
}

func TestTestAndExampleSources(t *testing.T) {
	for name, isTest := range map[string]bool{
		"src/orders.test.ts":         true,
		"test/orders.ts":             true,
		"src/__fixtures__/orders.ts": true,
		"src/mocks/orders.ts":        true,
		"examples/orders.ts":         true,
		"src/Button.stories.tsx":     true,
		"src/orders.ts":              false,
	} {
		_, fileContext := contextOf(t, name, "")
		if fileContext.IsTestSource() != isTest || (fileContext.TestSourceReason() == "Test or example source.") != isTest {
			t.Errorf("%s: test source %v, reason %q", name, fileContext.IsTestSource(), fileContext.TestSourceReason())
		}
	}
}

func TestEndToEndHelpersNeedAPackageNameAndAFixtureImport(t *testing.T) {
	fixture := "import { credentials } from './test-credentials';"
	for _, test := range []struct {
		folder, source string
		isTest         bool
	}{
		{"packages/e2e-browser", fixture, true},
		{"packages/browser", fixture, false},
		{"packages/e2e-browser", "import { key } from './config';", false},
	} {
		_, fileContext := contextOf(t, test.folder+"/service.ts", test.source)
		if fileContext.IsTestSource() != test.isTest {
			t.Errorf("%s %q: test source %v", test.folder, test.source, fileContext.IsTestSource())
		}
	}
}

func TestNonProductionGuardCoversOnlyItsThenBranch(t *testing.T) {
	context, fileContext := contextOf(t, "main.ts", `declare const process: any, isDev: boolean;
declare function probe(): void;
if (process.env.NODE_ENV !== 'production') probe(); else probe();
if (isDev) { probe(); }
probe();`)
	guarded := []bool{}
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			guarded = append(guarded, fileContext.UnderNonProductionGuard(node))
		}
	})
	if !slices.Equal(guarded, []bool{true, false, true, false}) {
		t.Errorf("guarded %v", guarded)
	}
}

func TestReviewCommentCannotDismissAProtectedScopeRule(t *testing.T) {
	for ruleID, want := range map[string]string{
		"probe-rule":              "Reviewed in source: the input is a fixed list",
		"prisma-scope-unverified": "",
	} {
		context, _ := contextOf(t, "main.ts", "// loadwise-reviewed "+ruleID+" -- the input is a fixed list\nprobe();")
		if got := requestnode.ReviewedReason(context.File, 1, ruleID); got != want {
			t.Errorf("%s: reason %q", ruleID, got)
		}
	}
}
