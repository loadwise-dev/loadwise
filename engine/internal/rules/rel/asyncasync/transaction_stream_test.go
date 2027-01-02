package asyncasync

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestStreamReturnedAfterCommit(t *testing.T) {
	const contract = `
interface ReadStream { read(): string }
interface QueryRunner {
  stream(query: string, onEnd?: () => void): Promise<ReadStream>
  release(): Promise<void>
  startTransaction(): Promise<void>
  commitTransaction(): Promise<void>
  rollbackTransaction(): Promise<void>
}
declare function connect(): QueryRunner
declare const other: QueryRunner;
`
	const guarded = `async function read(active: boolean, cancelled: boolean) {
  const runner = connect();
  let started = false;
  try {
    if (active) { await runner.startTransaction(); started = true; }
    const result = runner.stream("select 1");
    if (started) { await runner.commitTransaction(); }
    return result;
  } catch (error) {
    if (started) { try { await runner.rollbackTransaction(); } catch {} }
    throw error;
  }
}`
	var source strings.Builder
	source.WriteString(contract)
	for _, example := range []struct{ name, before, after string }{
		{"guarded", "", ""},
		{"enabled", "if (active)", "if (true)"},
		{"disabled", "if (active)", "if (false)"},
		{"zero", "if (active)", "if (0)"},
		{"negated", "if (active)", "if (!true)"},
		{"disabledInGuard", "if (active)", "if (active && false)"},
		{"activeInGuard", "if (active)", "if (active && true)"},
		{"missingQuery", "runner.stream(\"select 1\")", "runner.stream()"},
		{"rolledBack", "const result", "await runner.rollbackTransaction(); const result"},
		{"cancelledReturn", "const result", "if (cancelled) { await runner.rollbackTransaction(); return; } const result"},
		{"cancelledThrow", "const result", "if (cancelled) { await runner.rollbackTransaction(); throw new Error(); } const result"},
		{"cancelledContinue", "const result", "if (cancelled) { await runner.rollbackTransaction(); } const result"},
		{"activeExit", "const result", "if (active) return; const result"},
		{"activeRollback", "const result", "if (active) { await runner.rollbackTransaction(); return; } const result"},
		{"sharedGuard", "if (active) { await runner.startTransaction(); started = true; }", "if (active && cancelled) { await runner.startTransaction(); started = true; } if (cancelled) { await runner.rollbackTransaction(); return; }"},
		{"activeChanged", "const result", "active = false; if (active) return; const result"},
		{"inactiveExit", "const result", "if (!active) return; const result"},
		{"nestedRollback", "const result", "const cancel = () => runner.rollbackTransaction(); await cancel(); const result"},
		{"nestedCommit", "runner.stream(\"select 1\")", "runner.stream((await runner.commitTransaction(), \"select 1\"))"},
		{"otherRunner", "const result", "await other.rollbackTransaction(); const result"},
		{"shadowedRunner", "const result", "{ const runner = connect(); await runner.rollbackTransaction(); } const result"},
		{"releaseCallback", "const result = runner.stream(\"select 1\")", "const release = () => runner.release(); const result = runner.stream(\"select 1\", release)"},
		{"terminal", "const result", "try {} finally { return; } const result"},
		{"cleanup", "const result", "try {} finally { console.log('ready'); } const result"},
		{"outerFinally", "throw error;\n  }", "throw error;\n  } finally { return; }"},
		{"differentGuards", "if (started) { await runner.commitTransaction(); }", "await runner.commitTransaction();"},
		{"otherCommit", "runner.commitTransaction", "other.commitTransaction"},
		{"otherRollback", "runner.rollbackTransaction", "other.rollbackTransaction"},
		{"alreadySettled", "const result = runner", "const result = await runner"},
		{"handled", "runner.stream(\"select 1\")", "runner.stream(\"select 1\").catch(() => '')"},
		{"otherFlag", "if (started) { try", "if (active) { try"},
		{"neverStarted", "started = true", "started = false"},
		{"reset", "const result", "started = false; const result"},
		{"conditionalReset", "const result", "if (active) started = false; const result"},
		{"rethrow", "if (started) { try { await runner.rollbackTransaction(); } catch {} }", ""},
	} {
		body := strings.Replace(guarded, "function read(", "function "+example.name+"(", 1)
		source.WriteString(strings.Replace(body, example.before, example.after, 1) + "\n")
	}
	source.WriteString("namespace Other {\n" + strings.Replace(contract, "Promise<ReadStream>", "Promise<string>", 1) + guarded + "}\n")
	contextual := strings.Replace(guarded, "function read(", "function parseFirst(", 1)
	contextual = strings.Replace(contextual, "const result", "JSON.parse(raw); const result", 1)
	source.WriteString(strings.Replace(contextual, "throw error;", "console.warn('could not parse input'); throw error;", 1) + "\n")
	source.WriteString(`async function direct() {
  const runner = connect();
  try {
    await runner.startTransaction();
    const result = runner.stream("select 1");
    await runner.commitTransaction();
    return result;
  } catch (error) {
    await runner.rollbackTransaction();
    throw error;
  }
}`)
	project := testprogram.New(t, map[string]string{"read.ts": source.String()})
	file := project.File(t, "read.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		context.Scan.ProofOnlyRules = map[string]bool{promiseReturnRuleID: proofOnly}
		var confirmed []string
		var contextualReport bool
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			name := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text()
			if name == "parseFirst" && report.ContextualReason == earlierFailureReason && strings.Contains(report.Message, "before committing") {
				contextualReport = true
			}
			if report.Details != nil && report.Details.String("confidenceReason") == evidence.EscapedRejection {
				confirmed = append(confirmed, name)
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsReturnStatement(node) {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		if !slices.Equal(confirmed, []string{"guarded", "enabled", "activeInGuard", "cancelledReturn", "cancelledThrow", "activeChanged", "inactiveExit", "otherRunner", "shadowedRunner", "releaseCallback", "cleanup", "direct"}) {
			t.Errorf("proofOnly=%v confirmed %v", proofOnly, confirmed)
		}
		if !contextualReport {
			t.Errorf("proofOnly=%v missing contextual parse finding", proofOnly)
		}
	}
}
