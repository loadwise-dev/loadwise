package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestFloatingChainKeepsRejectionsCreatedByHandlers(t *testing.T) {
	checkAsyncReports(t, FloatingPromisesCheck, `
declare function load(): Promise<number>;
declare function report(error: unknown): void;
declare function retry(error: unknown): Promise<number>;
const rethrow = (error: unknown) => { throw error };
const again = (error: unknown): Promise<number> => load().catch(again);
const fallbackValue = () => 0;
const shared = (error: unknown) => {
  if (error) return load().catch(fallbackValue);
  return load().catch(fallbackValue);
};
async function logged() { load().catch(report) }
async function fallback() { load().then(null, () => 1) }
async function recovered() { load().catch(rethrow).catch(report) }
async function nested() { load().catch(() => load().catch(report)) }
async function siblings() { load().catch(shared) }
async function handledLater() { load().then(() => load(), report).catch(report) }
async function throwAgain() { load().catch(error => { throw error }) }
async function named() { load().catch(rethrow) }
async function declared() { load().catch(retry) }
async function recursive() { load().catch(again) }
async function asyncFailure() { load().catch(async () => { await load() }) }
async function forwarded() { load().catch(() => load()) }
async function failureBranch() { load().then(null, () => Promise.reject()) }
async function successBranch() { load().then(() => load(), report) }
async function invalid() { load().catch(0 as any) }
async function invalidPair() { load().then(undefined, false as any) }
async function maybePromise(value: Promise<number> | number) { Promise.resolve(value) }
async function plainValue(value: number) { Promise.resolve(value) }
`, []string{"throwAgain", "named", "declared", "recursive", "asyncFailure", "forwarded", "failureBranch", "successBranch", "invalid", "invalidPair", "maybePromise"})
}

func TestFloatingHelperEvidence(t *testing.T) {
	project := testprogram.New(t, map[string]string{"events.ts": `
declare function work(): Promise<void>;
declare const eventEmitter: { emitAsync(event: string): Promise<void> };
declare const connection: { emitAsync(event: string): Promise<void> };
class Hooks { async after() {} }
type Options = { propagate: boolean };
class Service {
  private ready() { return true }
  async clear(key: string, options?: Options) {
    if (!this.ready()) return;
    try { await work() } catch (error) {
      console.error(error);
      if (options?.propagate) throw error;
    }
  }
}
async function replaced(options?: Options) {
  try { await work() } catch (error) {
    options = {propagate: true};
    if (options?.propagate) throw error;
  }
}
async function recovery(options?: Options) {
  try { await work() } catch (error) {
    await work();
    if (options?.propagate) throw error;
  }
}
declare function unavailable(): Promise<boolean>;
async function setup(options?: Options) {
  if (await unavailable()) return;
  try { await work() } catch (error) { if (options?.propagate) throw error }
}
async function run(options?: Options) {
  try { await work() } catch (error) { if (options?.propagate) throw error }
}
run = async () => { throw Error() };
async function stable(options?: Options) {
  try { await work() } catch (error) { if (options?.propagate) throw error }
}
async function braced(options?: Options) {
  try { await work() } catch (error) { if (options?.propagate) { throw error } }
}
async function assertedAwait() {
  try { return (await work()) as any } catch {}
}
async function nonNullAwait() {
  try { return (await work())! } catch {}
}
async function unawaited() {
  try { return work()! } catch {}
}
async function empty() {}
async function riskyDefault(value = JSON.parse("{")) {}
let changed = async () => {};
changed = async () => { await work() };
const enqueue = async (options = { wait: true }) => {
  if (options.wait) { await work(); return }
  try { await work() } catch {}
}
async function publish(hooks: Hooks, service: Service, args: [string, Options]) {
  service.clear("item");
  service.clear("item", {propagate:true});
  service.clear(...args);
  replaced();
  recovery();
  setup();
  run();
  stable();
  braced();
  braced({propagate: true});
  assertedAwait();
  nonNullAwait();
  unawaited();
  eventEmitter.emitAsync("refresh");
  connection.emitAsync("refresh");
  hooks.after();
  empty();
  changed();
  riskyDefault();
  enqueue({ wait: false });
  enqueue({ wait: true });
}
`})
	file := project.File(t, "events.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		name := context.NodeText(report.Node.Expression())
		if report.ContextualReason != "" {
			name += " (contextual)"
		}
		got = append(got, name)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			FloatingPromisesCheck(node, context)
		}
	}
	want := []string{
		"service.clear (contextual)", "service.clear", "service.clear", "replaced", "recovery", "setup",
		"run", "stable (contextual)",
		"braced (contextual)", "braced", "assertedAwait (contextual)", "nonNullAwait (contextual)", "unawaited",
		"eventEmitter.emitAsync (contextual)", "connection.emitAsync", "hooks.after (contextual)", "empty (contextual)",
		"changed", "riskyDefault", "enqueue (contextual)", "enqueue",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("reports = %q, want %q", got, want)
	}
}

func TestRejectionCallbackContainsAwaitedChain(t *testing.T) {
	project := testprogram.New(t, map[string]string{"load.ts": `
declare function load(): Promise<string>; declare function send(value: string): void; declare const emitter: { on(name: string, run: () => void): void };
emitter.on("a", async () => { send(await load().then((value) => value, () => "x")) })
emitter.on("b", async () => { send(await load().catch(() => "x").finally(() => send("done"))) })
emitter.on("c", async () => { await load().then(send, console.error) })
emitter.on("d", async () => { await load().then(async () => { await load() }, console.error) })
emitter.on("e", async () => { await load().finally(() => send("done")) })
`})
	file := project.File(t, "load.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var got []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		line := 0
		for _, character := range file.Text()[:report.Node.Pos()+1] {
			if character == '\n' {
				line++
			}
		}
		got = append(got, line+1)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			Check(node, context)
		}
	}
	if want := []int{6, 7}; !slices.Equal(got, want) {
		t.Errorf("reported lines = %v, want %v", got, want)
	}
}
