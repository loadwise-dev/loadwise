package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func checkAsyncReports(t *testing.T, check func(*ast.Node, *rule.Context), source string, expected []string) {
	t.Helper()
	project := testprogram.New(t, map[string]string{"callbacks.ts": source})
	file := project.File(t, "callbacks.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var reported []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		owner := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration)
		reported = append(reported, owner.Name().Text())
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			check(node, context)
		}
	}
	if !slices.Equal(reported, expected) {
		t.Fatalf("reports = %q, want %q", reported, expected)
	}
}

func TestTimerIdentifierVariants(t *testing.T) {
	testprogram.IdentifierVariants(t, "schedule", `
import { setTimeout as schedule } from "node:timers";
declare function work(): Promise<void>;
function timer() { {{ref}}(async () => { await work() }, 1) }
function local(schedule: any) { {{ref}}(async () => { await work() }, 1) }
`, func(t *testing.T, source string) {
		checkAsyncReports(t, Check, source, []string{"timer"})
	})
}

func TestWorkerPortRequiresActualBinding(t *testing.T) {
	checkAsyncReports(t, Check, `
// import { parentPort } from "node:worker_threads";
const docs = "require('worker_threads')";
declare function work(): Promise<void>;
function unrelated(parentPort: any) { parentPort.on("message", async () => { await work() }) }
`, []string{"unrelated"})
	checkAsyncReports(t, Check, `
const { parentPort } = require("worker_threads");
declare function work(): Promise<void>;
function worker() { parentPort.on("message", async () => { await work() }) }
function shadowed(parentPort: any) { parentPort.on("message", async () => { await work() }) }
`, []string{"shadowed"})
	checkAsyncReports(t, Check, `
declare const require: any;
declare function work(): Promise<void>;
const { parentPort } = require("node:worker_threads");
function worker() { parentPort.on("message", async () => { await work() }) }
function customLoader(require: any) {
  const { parentPort } = require("node:worker_threads");
  parentPort.on("message", async () => { await work() })
}
function unrelatedMember() {
  const { other: parentPort } = require("node:worker_threads");
  parentPort.on("message", async () => { await work() })
}
function unrelatedModule() {
  const { parentPort } = require("custom");
  parentPort.on("message", async () => { await work() })
}
`, []string{"customLoader", "unrelatedMember", "unrelatedModule"})
}

func TestCallbackPrivateRecoveryBindings(t *testing.T) {
	checkAsyncReports(t, Check, `
declare function load(): Promise<string>;
function stable() {
  class Task {
    private readonly read = async () => { try { return await load() } catch { return "" } }
    start() {
      setTimeout(async () => { await this.read() })
      setTimeout(async () => { await this["read"]() })
    }
  }
}
function replaced() {
  class Task {
    private read = async () => { try { return await load() } catch { return "" } }
    start() {
      this.read = load
      setTimeout(async () => { await this["read"]() })
    }
  }
}
function dynamic() {
  class Task {
    private read = async () => { try { return await load() } catch { return "" } }
    start(key: string) { setTimeout(async () => { await this[key]() }) }
  }
}
`, []string{"replaced", "dynamic"})
}

func TestOnlyRegisteredAsyncCallbacksRun(t *testing.T) {
	checkAsyncReports(t, Check, `
import { setTimeout as schedule } from "node:timers";
import * as timers from "timers";
import { setImmediate } from "node:timers/promises";
declare function load(): Promise<void>;
declare const cron: any, emitter: any, save: (task: () => Promise<void>) => void;
function timer() { setTimeout(async () => { await load() }, 1) }
function timerPayload() { setTimeout(save, 1, async () => { await load() }) }
function promiseValue() { setImmediate(async () => { await load() }) }
function localTimer(setInterval: (job: () => Promise<void>) => Promise<void>) { return setInterval(async () => { await load() }) }
function alias() { schedule(async () => { await load() }, 1) }
function namespace() { timers.setImmediate(async () => { await load() }) }
function qualified() { globalThis.setTimeout(async () => { await load() }, 1) }
function microtask() { queueMicrotask(async () => load()) }
function localMicrotask(queueMicrotask: (job: () => Promise<void>) => Promise<void>) { return queueMicrotask(async () => load()) }
function tick() { process.nextTick((async () => { await load() })) }
function tickPayload() { process.nextTick(save, async () => { await load() }) }
function listener() { emitter.on("ready", (async () => { await load() }) as () => Promise<void>) }
function job() { cron.schedule("* * * * *", async () => { await load() }) }
function generator() { emitter.once("ready", async function* () { yield await load() }) }
function visitor() { emitter.on(() => true, async () => { await load() }) }
`, []string{"timer", "alias", "namespace", "qualified", "microtask", "tick", "listener", "job"})
}

func TestAsyncCallbackFailuresAfterRecovery(t *testing.T) {
	checkAsyncReports(t, Check, `
declare function load(): Promise<string>;
declare const emitter: any;
function rethrows() { emitter.on("ready", async () => { try { await load() } catch (error) { throw error } }) }
function rejected() { emitter.on("ready", async () => { try { await load() } catch (error) { return Promise.reject(error) } }) }
function finallyThrows() { setTimeout(async () => { try { await load() } catch {} finally { throw Error() } }) }
function nestedHandler() { setTimeout(async () => { try { try { await load() } catch (error) { throw error } } catch {} }) }
function recovered() { setTimeout(async () => { try { await load() } catch { return "fallback" } }) }
function nestedThrow() { setTimeout(async () => { try { await load() } catch { const fail = () => { throw Error() } } }) }
function replaced() { setTimeout(async () => { try { await load() } catch { return Promise.resolve("fallback") } }) }
function forwarded() { setTimeout(async () => { try { await load() } catch { return load() } }) }
function handled() { setTimeout(async () => { try { await load() } catch { return load().catch(() => "fallback") } }) }
function implicitReturn() { setTimeout(async () => load()) }
function implicitRecovery() { setTimeout(async () => load().catch(() => "fallback")) }
function promisePayload() { setTimeout(async () => ({ result: load() })) }
function fulfilled() { setTimeout(async () => { await Promise.resolve("ready") }) }
function adopted() { setTimeout(async () => { await Promise.resolve(load()) }) }
async function recover() { try { return await load() } catch { return "fallback" } }
function handledByHelper() { setTimeout(async () => recover()) }
function unguardedThrow() { setTimeout(async () => { throw Error("failed") }) }
`, []string{"rethrows", "rejected", "finallyThrows", "forwarded", "implicitReturn", "adopted", "unguardedThrow"})
}

func TestOmittedChainCallbacksPreserveEarlierRecovery(t *testing.T) {
	checkAsyncReports(t, Check, `
declare function load(): Promise<string>;
function omittedFulfillment() { setTimeout(async () => { await load().then(undefined, () => "fallback") }) }
function nullFulfillment() { setTimeout(async () => load().then(null, () => "fallback")) }
function omittedFinally() { setTimeout(async () => { await load().catch(() => "fallback").finally() }) }
function omittedCatch() { setTimeout(async () => { await load().catch(() => "fallback").catch() }) }
function omittedThen() { setTimeout(async () => { await load().catch(() => "fallback").then() }) }
function stillRejects() { setTimeout(async () => { await load().then(null, undefined) }) }
function rethrow() { setTimeout(async () => { await load().then(undefined, (error) => { throw error }) }) }
function newFailure() { setTimeout(async () => { await load().catch(() => "fallback").finally(() => load()) }) }
`, []string{"stillRejects", "rethrow", "newFailure"})
}

func TestArrayForEachRunsOnlyOrdinaryCallbacks(t *testing.T) {
	checkAsyncReports(t, FloatingPromisesCheck, `
declare function load(): Promise<void>;
function ordinary() { [1].forEach(async () => { await load() }) }
function wrapped() { [1].forEach((async () => { await load() }) as () => Promise<void>) }
function generator() { [1].forEach(async function* () { yield await load() }) }
`, []string{"ordinary", "wrapped"})
}

func TestProbotRegistrationUsesImportedReceiver(t *testing.T) {
	checkAsyncReports(t, Check, `
import type { Probot as WebhookApp } from "probot";
import { Probot as Application } from "probot";
import type { Probot } from "./unrelated";
declare function load(): Promise<void>;
function typed(app: WebhookApp) { app.on("push", async () => { await load() }) }
function constructed() {
  const app = new Application({ appId: 1 });
  app.on(["push", "pull_request"], async () => { await load() });
}
function unrelated(app: Probot) { app.on("push", async () => { await load() }) }
function shadow() {
  class Application { on(_event: string, _handler: () => void) {} }
  const app = new Application();
  app.on("push", async () => { await load() });
}
function otherEmitter(app: WebhookApp, bus: any) { bus.on("push", async () => { await load() }) }
`, []string{"unrelated", "shadow", "otherEmitter"})
}
