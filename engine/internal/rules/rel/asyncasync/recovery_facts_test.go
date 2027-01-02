package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func cachedRecoveries(memo *recoveryMemo) int {
	count := 0
	for _, node := range memo.nodes {
		if node != nil {
			count++
		}
	}
	return count
}

func TestCatchFactsSharedAcrossPromiseRules(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"jobs.ts": `declare function load(): Promise<number>;
export async function safe() { try { return await load() } catch { return 0 } }
export async function unsafe() { try { return await load() } catch (error) { throw error } }
export async function cleanup() { try { return await load() } catch { return 0 } finally { await load() } }`,
		"start.ts": `import { safe, unsafe, cleanup } from "./jobs";
export async function start() { safe(); unsafe(); cleanup(); }`,
		"read.ts": `import { safe, unsafe, cleanup } from "./jobs";
export async function first() { try { return safe() } catch { return -1 } }
export async function second() { try { return unsafe() } catch { return -1 } }
export async function third() { try { return cleanup() } catch { return -1 } }`,
	})
	var guards []*ast.Node
	for _, node := range tsx.Preorder(project.File(t, "jobs.ts")) {
		if ast.IsTryStatement(node) {
			guards = append(guards, node)
		}
	}
	want := []bool{true, false, false}
	for _, file := range []string{"start.ts", "read.ts"} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
		var contextual []bool
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			contextual = append(contextual, report.ContextualReason != "")
		}
		for _, node := range tsx.Preorder(context.File) {
			if ast.IsCallExpression(node) && file == "start.ts" {
				FloatingPromisesCheck(node, context)
			} else if ast.IsReturnStatement(node) && file == "read.ts" && node.Expression() != nil {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		if !slices.Equal(contextual, want) {
			t.Errorf("%s contextual reports %v, want %v", file, contextual, want)
		}
		completed := recoveryFacts(context, containedCatches)
		for index, guard := range guards {
			if got, known := completed.lookup(guard); !known || got != want[index] {
				t.Errorf("%s guard %d cached=%t contained=%t", file, index, known, got)
			}
		}
	}
	// Forking reuses the syntax. The new checker must start with no facts.
	fork := project.Program.LoadwiseFork(project.Program.Host())
	typeChecker, release := fork.GetTypeChecker(t.Context())
	defer release()
	program := &rule.Program{TS: fork, Checker: typeChecker, Scan: project.Engine.Scan, FS: project.FS}
	refreshed := rule.NewContext(program.Scan, program, project.File(t, "read.ts"), "rel")
	if cachedRecoveries(recoveryFacts(refreshed, containedCatches)) != 0 {
		t.Fatal("reused catch facts from an earlier program")
	}
}

func TestCatchFactsDoNotCoverParameterEvaluation(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"actions.ts": `declare function defaults(): object;
declare function load(options: object): Promise<number>;
async function run(options = defaults()) {
  try { return await load(options) } catch { return 0 }
}
export async function start() {
  run({});
  run();
  run({});
}`,
	})
	file := project.File(t, "actions.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var contextual []bool
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		contextual = append(contextual, report.ContextualReason != "")
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			FloatingPromisesCheck(node, context)
		}
	}
	if !slices.Equal(contextual, []bool{true, false, true}) {
		t.Fatalf("unexpected recovery for calls with different arguments: %v", contextual)
	}
}

func TestHandlerFactsExcludeActiveSearches(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"actions.ts": `declare function load(): Promise<number>;
const fallback = () => 1;
const nested = () => load().catch(fallback);
const recursive = (): Promise<number> => load().catch(recursive);
const fail = () => { throw Error() };
load().catch(nested);
load().catch(recursive);
load().catch(fail);
load().catch(fallback);`,
	})
	file := project.File(t, "actions.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	completed := recoveryFacts(context, handledRejections)
	var chains []*ast.Node
	for _, statement := range tsx.Statements(file.AsNode()) {
		if ast.IsExpressionStatement(statement) {
			chains = append(chains, statement.Expression())
		}
	}
	for index, want := range []bool{true, false, false, true} {
		call := chains[index]
		if rejectionHandled(call, context) != want || chainHandlesRejection(call, context) != want {
			t.Fatalf("unexpected handling for %s", context.NodeText(call))
		}
		handler := stableLocalHelper(argumentAt(call, 0), context)
		if got, known := completed.lookup(handler); !known || got != want || cachedRecoveries(completed) != index+1 {
			t.Fatalf("handler %d cached=%t handled=%t entries=%d", index, known, got, cachedRecoveries(completed))
		}
	}
	argument := argumentAt(chains[0], 0)
	fallback := stableLocalHelper(argumentAt(chains[3], 0), context)
	if handlesRejection(argument, context, map[*ast.Node]bool{fallback: false}) {
		t.Fatal("nested lookup ignored an unfinished ancestor")
	}
	if !handlesRejection(argument, context, nil) {
		t.Fatal("nested analysis overwrote a completed handler")
	}
}

func TestRecoveryMemoEviction(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"actions.ts": `declare function load(): Promise<number>;
async function jobs() {
  try { await load() } catch { return 0 }
  try { await load() } catch (error) { throw error }
  try { await load() } catch { return 2 }
  try { await load() } catch (error) { throw error }
  try { await load() } catch (error) { throw error }
  try { await load() } catch { return 5 }
}`,
	})
	file := project.File(t, "actions.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var guards []*ast.Node
	for _, node := range tsx.Preorder(file) {
		if ast.IsTryStatement(node) {
			guards = append(guards, node)
		}
	}
	memo := recoveryFacts(context, containedCatches)
	for pass := range 2 {
		for index, want := range []bool{true, false, true, false, false, true} {
			if got := catchesWithoutRethrow(guards[index], context); got != want {
				t.Fatalf("pass %d guard %d contained=%t", pass, index, got)
			}
		}
		if _, known := memo.lookup(guards[0]); known || cachedRecoveries(memo) != recentRecoveries {
			t.Fatal("one-off guards were retained beyond the memo capacity")
		}
	}
}
