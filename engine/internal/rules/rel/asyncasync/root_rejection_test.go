package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRootRejectionAcrossRules(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"jobs.ts": `
export async function remote() { await Promise.reject(new Error()) }
export async function guarded() { check() }
function check() { throw new Error() }
export async function quiet() { return 1 }`,
		"start.ts": `import {remote, guarded, quiet} from "./jobs";
export async function start() { remote(); guarded(); quiet() }`,
		"read.ts": `import {remote, guarded, quiet} from "./jobs";
export async function first() { try { return remote() } catch { return -1 } }
export async function second() { try { return guarded() } catch { return -1 } }
export async function third() { try { return quiet() } catch { return -1 } }`,
	})
	program := project.Engine
	for _, filename := range []string{"start.ts", "read.ts"} {
		context := rule.NewContext(program.Scan, program, project.File(t, filename), "rel")
		var confirmed []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidence") == "confirmed" {
				value := report.Node
				if ast.IsReturnStatement(value) {
					value = value.Expression()
				}
				confirmed = append(confirmed, context.NodeText(value))
			}
		}
		for _, node := range tsx.Preorder(context.File) {
			if filename == "start.ts" && ast.IsCallExpression(node) {
				FloatingPromisesCheck(node, context)
			} else if filename == "read.ts" && ast.IsReturnStatement(node) {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		if !slices.Equal(confirmed, []string{"remote()", "guarded()"}) {
			t.Fatalf("%s confirmed %v", filename, confirmed)
		}
		// The synchronous guard is found by the fallback even on a cached miss.
		memo := recoveryFacts(context, rootRejections)
		for _, node := range tsx.Statements(project.File(t, "jobs.ts").AsNode()) {
			name := node.Name().Text()
			rejects, known := memo.lookup(node)
			if known != (name != "check") || rejects != (name == "remote") {
				t.Fatalf("%s %s known=%t rejects=%t", filename, name, known, rejects)
			}
		}
		if memo.next != 3 {
			t.Fatalf("%s recomputed completed searches", filename)
		}
	}
	fresh := &rule.Program{TS: program.TS, Checker: program.Checker, Scan: program.Scan, FS: program.FS}
	context := rule.NewContext(fresh.Scan, fresh, project.File(t, "read.ts"), "rel")
	if cachedRecoveries(recoveryFacts(context, rootRejections)) != 0 {
		t.Fatal("shared results across programs")
	}
}

func TestRootRejectionExcludesUnstableAndArgumentDependentCalls(t *testing.T) {
	project := testprogram.New(t, map[string]string{"calls.ts": `
declare const enabled: boolean;
async function conditional(flag?: boolean) { if (flag) await Promise.reject() }
async function replaced() { await Promise.reject() }
replaced = async () => {};
conditional();
conditional(enabled);
conditional(false);
replaced();`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "calls.ts"), "rel")
	var results []bool
	for _, statement := range tsx.Statements(context.File.AsNode()) {
		if ast.IsExpressionStatement(statement) && ast.IsCallExpression(statement.Expression()) {
			call := statement.Expression()
			results = append(results, discardedRejection(call, inspectableHelper(call, context), context))
		}
	}
	if !slices.Equal(results, []bool{false, true, false, false}) || cachedRecoveries(recoveryFacts(context, rootRejections)) != 0 {
		t.Fatalf("non-shareable calls returned %v or entered the memo", results)
	}
}
