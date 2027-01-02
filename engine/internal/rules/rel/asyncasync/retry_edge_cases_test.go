package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRetryLoopBreakAndWaitTargets(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare function sleep(ms: number): Promise<void>;
async function nestedLoop() {
  while (true) { try { for (const item of [1, 2]) { await fetch("/jobs"); break } } catch {} }
}
async function nestedSwitch(key: string) {
  while (true) { try { switch (key) { case "job": await fetch("/jobs"); break } } catch {} }
}
async function labeledExit() {
  retry: while (true) { try { for (const item of [1, 2]) { await fetch("/jobs"); break retry } } catch {} }
}
async function unusedDeclaration() {
  while (true) { try { return await fetch("/jobs") } catch { function later() { return sleep(100) } } }
}
async function unusedArrow() {
  while (true) { try { return await fetch("/jobs") } catch { const later = () => sleep(100) } }
}
async function calledDelay() {
  while (true) { try { return await fetch("/jobs") } catch { function later() { return sleep(100) } await later() } }
}
async function calledArrow() {
  while (true) { try { return await fetch("/jobs") } catch { const later = () => sleep(100); await later() } }
}
async function deferredWait() {
  while (true) { try { return await fetch("/jobs") } catch { await new Promise(done => setTimeout(done, 100)) } }
}
async function ordinaryDelay() {
  while (true) { try { return await fetch("/jobs") } catch { await sleep(100) } }
}
async function multipleRequests() {
  while (true) { try { await fetch("/first"); await fetch("/second"); break } catch {} }
}
`, []string{"labeledExit", "unusedDeclaration", "unusedArrow", "multipleRequests", "multipleRequests"})
}

func TestRetryWaitOnSuccessOnly(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare function sleep(ms: number): Promise<void>;
async function successOnly() {
  for (;;) {
    try {
      const result = await fetch("/jobs");
      await sleep(100);
      return result;
    } catch { continue; }
  }
}
async function betweenRequests() {
  while (true) { try { await fetch("/first"); await sleep(100); return await fetch("/second") } catch {} }
}
async function beforeRequest() {
  while (true) { try { await sleep(100); return await fetch("/jobs") } catch {} }
}
async function catchDelay() {
  while (true) { try { await fetch("/jobs"); await sleep(100); break } catch { await sleep(100) } }
}
async function finallyDelay() {
  while (true) { try { await fetch("/jobs"); await sleep(100); break } catch {} finally { await sleep(100) } }
}
async function loopDelay() {
  while (true) { try { await fetch("/jobs"); await sleep(100); break } catch {} await sleep(100) }
}
async function deferredRequest() {
  while (true) { try { const pending = fetch("/jobs"); await sleep(100); return await pending } catch {} }
}
`, []string{"successOnly", "betweenRequests"})
}

func TestRetryFinallyControlsNextAttempt(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare function sleep(ms: number): Promise<void>;
declare function cleanup(): void;
async function finalBreak() {
  while (true) { try { await fetch("/jobs"); await sleep(100); return } catch { continue } finally { break } }
}
async function finalReturn() {
  while (true) { try { await fetch("/jobs"); await sleep(100); return } catch {} finally { cleanup(); return } }
}
async function finalThrow() {
  while (true) { try { await fetch("/jobs"); await sleep(100); return } catch { continue } finally { throw Error() } }
}
async function outerFinally() {
  while (true) {
    try { try { await fetch("/jobs"); await sleep(100); return } catch { continue } }
    finally { break }
  }
}
async function finalCleanup() {
  while (true) { try { await fetch("/jobs"); await sleep(100); return } catch { continue } finally { cleanup() } }
}
async function finalConditionalExit(stop: boolean) {
  while (true) { try { await fetch("/jobs"); await sleep(100); return } catch {} finally { if (stop) break } }
}
async function finalRetry(retry: boolean) {
  while (true) { try { await fetch("/jobs"); await sleep(100); return } catch {} finally { if (retry) continue; break } }
}
`, []string{"finalCleanup", "finalConditionalExit", "finalRetry"})
}

func TestRetryDelayInForIncrementor(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare function sleep(ms: number): Promise<void>;
async function incrementDelay() {
  for (let attempt = 0; attempt < 3; attempt++, await sleep(100)) {
    try { const result = await fetch("/jobs"); await sleep(100); return result } catch { continue }
  }
}
async function directDelay() {
  for (;; await sleep(100)) { try { return await fetch("/jobs") } catch {} }
}
async function delayBeforeIncrement() {
  for (let attempt = 0; attempt < 3; await sleep(100), attempt++) {
    try { await fetch("/jobs"); await sleep(100); return } catch { continue }
  }
}
async function plainIncrement() {
  for (let attempt = 0; attempt < 3; attempt++) {
    try { const result = await fetch("/jobs"); await sleep(100); return result } catch { continue }
  }
}
async function conditionalDelay(pause: boolean) {
  for (;; pause && await sleep(100)) { try { return await fetch("/jobs") } catch {} }
}
async function dormantDelay() {
  for (;; async () => await sleep(100)) { try { return await fetch("/jobs") } catch {} }
}
async function detachedIncrementDelay() {
  for (let attempt = 0; attempt < 3; attempt++, sleep(100)) { try { return await fetch("/jobs") } catch {} }
}
`, []string{"plainIncrement", "conditionalDelay", "dormantDelay", "detachedIncrementDelay"})
}

func TestDiscardedPromiseDelay(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare function sleep(ms: number): Promise<void>;
declare function sleepSync(ms: number): void;
async function ignoredDelay() {
  while (true) { try { return await fetch("/jobs") } catch { void sleep(100) } }
}
async function detachedDelay() {
  while (true) { try { return await fetch("/jobs") } catch { sleep(100) } }
}
async function detachedTimer() {
  while (true) { try { return await fetch("/jobs") } catch { setTimeout(() => {}, 100) } }
}
async function discardedTimer() {
  while (true) { try { return await fetch("/jobs") } catch { void setTimeout(() => {}, 100) } }
}
async function shadowedTimer(setTimeout: (ms: number) => void) {
  while (true) { try { return await fetch("/jobs") } catch { setTimeout(100) } }
}
async function awaitedTimer() {
  while (true) { try { return await fetch("/jobs") } catch { await new Promise(done => { setTimeout(done, 100) }) } }
}
async function synchronousDelay() {
  while (true) { try { return await fetch("/jobs") } catch { sleepSync(100) } }
}
async function observedDelay() {
  while (true) { try { return await fetch("/jobs") } catch { void (await sleep(100)) } }
}
`, []string{"ignoredDelay", "detachedDelay", "detachedTimer", "discardedTimer"})
}

func TestEffectiveRetryOptions(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/bullmq/index.d.ts": "export class Queue { add(name: string, data: object, options?: object): Promise<void>; }",
		"node_modules/bull/index.d.ts":   "export class Queue { add(data: object, options: object): Promise<void>; add(name: string, data: object, options: object): Promise<void>; }",
		"jobs.ts": `
import { Queue } from "bullmq";
import { Queue as LegacyQueue } from "bull";
import retry from "axios-retry";
declare const client: unknown, key: string, jobName: any;
const jobs = new Queue(), legacy = new LegacyQueue();
function payload() { jobs.add(jobName, {attempts: 3}) }
function named() { jobs.add(jobName, {}, {attempts: 3}) }
function legacyShorthand() { legacy.add({}, {attempts: 3}) }
function legacyNamed() { legacy.add("job", {}, {attempts: 3}) }
function overwritten() { jobs.add("first", {}, {attempts: 3, ["attempts"]: 1}) }
function effective() { jobs.add("second", {}, {attempts: 1, ["attempts"]: 3}) }
function delayed() { jobs.add("third", {}, {attempts: 3, backoff: {delay: 1000}}) }
function computed() { retry(client, {[key]: () => 1000}) }
function immediate() { retry(client, {["retries"]: 3}) }
function disabled() { retry(client, {retries: 0}) }
function disabledLast() { retry(client, {retries: 3, ["retries"]: 0}) }
function enabledLast() { retry(client, {retries: 0, ["retries"]: 3}) }
function withDelay() { retry(client, {["retryDelay"]: () => 1000}) }
`,
	})
	file := project.File(t, "jobs.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var reported []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		owner := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration)
		reported = append(reported, owner.Name().Text())
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			RetryBackoffCheck(node, context)
		}
	}
	expected := []string{"named", "legacyShorthand", "legacyNamed", "effective", "immediate", "enabledLast"}
	if !slices.Equal(reported, expected) {
		t.Fatalf("reports = %q, want %q", reported, expected)
	}
}
