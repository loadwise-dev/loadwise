package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRetryContinueBeforeDelay(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare function sleep(ms: number): Promise<void>;
async function immediate() {
  while (true) {
    try { return await fetch("/inventory") }
    catch { continue }
  }
}
async function bypassDelay() {
  while (true) {
    try { return await fetch("/inventory") }
    catch (error) {
      if (error instanceof TypeError) continue;
      await sleep(500);
    }
  }
}
async function exitBeforeDelay() {
  while (true) {
    try { return await fetch("/inventory") }
    catch (error) {
      if (error instanceof TypeError) throw error;
      await sleep(500);
    }
  }
}
async function delayInCleanup() {
  while (true) {
    try { return await fetch("/inventory") }
    catch (error) {
      if (error instanceof TypeError) continue;
      throw error;
    } finally { await sleep(500) }
  }
}
`, []string{"immediate", "bypassDelay"})
}

func TestRetryReturnVsScopedDisposal(t *testing.T) {
	const source = `
async function read() { throw new Error("offline") }
async function escapesRecovery() {
  for (let attempt = 0; attempt < 2; attempt++) {
    try { return read() } catch { continue }
  }
}
async function reachesRecovery() {
  for (let attempt = 0; attempt < 2; attempt++) {
    try { return await read() } catch { continue }
  }
}
class Snapshot {
  closed = false;
  [Symbol.dispose]() { this.closed = true }
  async read() {
    await Promise.resolve();
    if (this.closed) throw new Error("closed");
    return 1;
  }
}
async function closesBeforeRead(queue: Snapshot[]) {
  for (const item of queue) {
    using snapshot = item;
    if (snapshot.closed) continue;
    return snapshot.read();
  }
}
async function holdsDuringRead(queue: Snapshot[]) {
  for (const item of queue) {
    using snapshot = item;
    if (snapshot.closed) continue;
    return await snapshot.read();
  }
}
async function afterLoop(queue: Snapshot[], fallback: Snapshot) {
  for (const item of queue) {
    using snapshot = item;
    if (snapshot.closed) continue;
    return await snapshot.read();
  }
  return fallback.read();
}
`
	project := testprogram.New(t, map[string]string{"inventory.ts": source})
	file := project.File(t, "inventory.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		context.Scan.ProofOnlyRules = map[string]bool{promiseReturnRuleID: proofOnly}
		var got []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			name := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text()
			got = append(got, name)
			switch name {
			case "escapesRecovery":
				if report.ContextualReason != "" || report.Details == nil ||
					report.Details.String("confidence") != "confirmed" ||
					report.Details.String("confidenceReason") != evidence.EscapedRejection {
					t.Error("expected proof of an escaping rejection")
				}
			case "closesBeforeRead":
				if report.ContextualReason == "" || report.Details != nil {
					t.Error("disposal alone should remain contextual")
				}
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsReturnStatement(node) {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		want := []string{"escapesRecovery"}
		if !proofOnly {
			want = append(want, "closesBeforeRead")
		}
		if !slices.Equal(got, want) {
			t.Fatalf("proofOnly=%t got %v, want %v", proofOnly, got, want)
		}
	}
}
