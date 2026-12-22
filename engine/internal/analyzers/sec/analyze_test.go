package sec

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	_ "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// The emoji is two UTF-16 code units and four bytes, so second() sits at column 26, not 28.
const reportSource = "// loadwise-reviewed reviewed-rule -- checked by hand\nfirst(); const s = \"\U0001F600\"; second();\n"

func securityTestContext(t *testing.T, policy *rule.Policy) *rule.Context {
	t.Helper()
	const fileName = "/repo/app.ts"
	fileSystem := vfstest.FromMap(map[string]string{fileName: reportSource}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	config := tsoptions.NewParsedCommandLine(options, []string{fileName}, tspath.ComparePathsOptions{CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: config, Host: compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil), SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	loadwiseProgram := &rule.Program{TS: program, Checker: typeChecker, FS: fileSystem}
	t.Cleanup(loadwiseProgram.Track())
	scan := &rule.Scan{CurrentDirectory: "/repo", FS: fileSystem, Policy: policy}
	return rule.NewContext(scan, loadwiseProgram, program.GetSourceFile(fileName), "sec")
}

// stubReasons replaces the linked reason sources for one test.
func stubReasons(t *testing.T, testSource string, declared string) {
	t.Helper()
	savedTestSource, savedDeclared, savedContextOf := fileTestSourceReason, declaredProtectionReason, securityContextOf
	fileTestSourceReason = func(*rule.Context) string { return testSource }
	declaredProtectionReason = func(*rule.Context, *ast.Node, string, *rule.Object) string { return declared }
	securityContextOf = func(*rule.Context) *model.SecurityRuleContext { return &model.SecurityRuleContext{} }
	t.Cleanup(func() {
		fileTestSourceReason, declaredProtectionReason, securityContextOf = savedTestSource, savedDeclared, savedContextOf
	})
}

func calleeName(node *ast.Node) string {
	return node.AsCallExpression().Expression.Text()
}

func findingKeys(findings []*rule.Finding) [][3]any {
	keys := make([][3]any, len(findings))
	for index, finding := range findings {
		keys[index] = [3]any{finding.Line(), finding.Column(), finding.RuleID()}
	}
	return keys
}

func TestReportDeduplicatesSortsAndCountsUTF16Columns(t *testing.T) {
	stubReasons(t, "", "")
	context := securityTestContext(t, nil)
	analyzeWith(context, func(hook rule.Hook, node *ast.Node) {
		if hook != HookCall {
			return
		}
		if calleeName(node) == "second" {
			for _, ruleID := range []string{"beta", "alpha", "Alpha", "alpha"} {
				context.Report(node, ruleID, "message", "", nil)
			}
			return
		}
		context.Report(node, "zeta", "message", "", nil)
	})
	got := findingKeys(context.Findings())
	want := [][3]any{{2, 1, "zeta"}, {2, 26, "alpha"}, {2, 26, "Alpha"}, {2, 26, "beta"}}
	if len(got) != len(want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("findings = %v, want %v", got, want)
		}
	}
}

func TestReportReasonPrecedence(t *testing.T) {
	models := &rule.Policy{Data: map[string]json.RawMessage{"security": json.RawMessage(`{"models":{"sanitizers":["clean"]}}`)}}
	for _, example := range []struct {
		name       string
		policy     *rule.Policy
		callee     string
		ruleID     string
		contextual string
		want       string
	}{
		{"reviewed before declared", models, "first", "reviewed-rule", "rule context", "Reviewed in source: checked by hand"},
		{"declared before contextual", models, "first", "other-rule", "rule context", "declared"},
		{"contextual without models", nil, "first", "other-rule", "rule context", "rule context"},
		{"test source last", nil, "second", "other-rule", "", "test source"},
		{"review names one rule", nil, "first", "other-rule", "", "test source"},
	} {
		t.Run(example.name, func(t *testing.T) {
			stubReasons(t, "test source", "declared")
			context := securityTestContext(t, example.policy)
			analyzeWith(context, func(hook rule.Hook, node *ast.Node) {
				if hook == HookCall && calleeName(node) == example.callee {
					context.Report(node, example.ruleID, "message", example.contextual, nil)
				}
			})
			findings := context.Findings()
			if len(findings) != 1 {
				t.Fatalf("findings = %v", findingKeys(findings))
			}
			if got := findings[0].String("contextualReason"); got != example.want {
				t.Fatalf("contextualReason = %q, want %q", got, example.want)
			}
		})
	}
}
