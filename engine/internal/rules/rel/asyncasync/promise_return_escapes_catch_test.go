package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestEscapedRejectionEvidence(t *testing.T) {
	const source = `
async function read() { throw new Error("failed") }
async function direct() { try { return read() } catch { return 0 } }
async function dynamic(flag: boolean) { try { return flag ? import("./a") : import("./b") } catch { return 0 } }
async function network() { try { return fetch("/items") } catch { return 0 } }
async function decode(response: Response) { try { return response.json() } catch { return 0 } }
async function custom(response: { json(): Promise<string> }) { try { return response.json() } catch { return 0 } }
async function shadow(fetch: () => Promise<string>) { try { return fetch() } catch { return 0 } }
async function explicit() { try { return Promise.reject("failed") } catch { return 0 } }
async function retry() { try { return read() } catch { return read() } }
async function cleanup() { try { return read() } finally { lease.release() } }
declare const lease: { release(): void };
`
	project := testprogram.New(t, map[string]string{"read.ts": source, "a.ts": "export {}", "b.ts": "export {}"}, func(options *core.CompilerOptions) {
		options.Lib = append(options.Lib, "lib.dom.d.ts")
	})
	file := project.File(t, "read.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var reported, confirmed []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		name := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text()
		reported = append(reported, name)
		if report.Details != nil && report.Details.String("confidence") == "confirmed" &&
			report.Details.String("confidenceReason") == evidence.EscapedRejection {
			confirmed = append(confirmed, name)
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsReturnStatement(node) {
			CheckPromiseReturnEscapesCatch(node, context)
		}
	}
	if !slices.Equal(reported, []string{"direct", "dynamic", "network", "decode", "custom", "shadow", "explicit", "retry", "cleanup"}) ||
		!slices.Equal(confirmed, []string{"direct", "dynamic", "network", "decode"}) {
		t.Fatalf("reported %v, confirmed %v", reported, confirmed)
	}
}

func TestEscapedRejectionEvidenceFromEvents(t *testing.T) {
	const source = `
declare const stream: { on(name: string, listener: (error: unknown) => void): void }
async function reader() { try {
  return new Promise((resolve, reject) => {
    const input = new FileReader()
    input.onload = () => resolve(input.result)
    input.onerror = reject
  })
} catch { return null } }
async function streaming() { try {
  return new Promise((resolve, reject) => { stream.on("error", err => { reject(err) }) })
} catch { return null } }
async function resolved() { try {
  return new Promise((resolve, reject) => { resolve(1); stream.on("error", reject) })
} catch { return null } }
async function hidden() { try {
  return new Promise((resolve, reject) => { stream.on("error", (reject: any) => reject()) })
} catch { return null } }
async function ignores() { try {
  return new Promise((resolve, reject) => { stream.on("error", () => resolve(1)) })
} catch { return null } }
`
	project := testprogram.New(t, map[string]string{"events.ts": source}, func(options *core.CompilerOptions) {
		options.Lib = append(options.Lib, "lib.dom.d.ts")
	})
	file := project.File(t, "events.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	for _, proofOnly := range []bool{false, true} {
		context.Scan.ProofOnlyRules = map[string]bool{promiseReturnRuleID: proofOnly}
		var confirmed []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidenceReason") == evidence.EscapedRejection {
				confirmed = append(confirmed, tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text())
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsReturnStatement(node) {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		if !slices.Equal(confirmed, []string{"reader", "streaming"}) {
			t.Fatalf("proofOnly %t confirmed %q", proofOnly, confirmed)
		}
	}
}

func TestPromiseReturnedBeforeCleanup(t *testing.T) {
	const source = `
declare function rebuild(): Promise<number>;
declare function acquire(): Promise<any>;
declare const lease: {release(): Promise<void>, close(): Promise<void>, log(): void};
declare const client: {query(): Promise<number>, release(): void};
async function guarded() { try { return rebuild() } finally { await lease.release() } }
async function scoped() { await using handle = await acquire(); if (handle) return rebuild() }
async function database() { try { return client.query() } finally { client.release() } }
async function indexed() { try { return client.query() } finally { client["release"]() } }
async function both() {
  try {
    using task = {
      value: 1,
      [Symbol.dispose]() {},
      async read() { await Promise.resolve(); return this.value }
    };
    return task.read();
  } finally { client.release() }
}
async function dynamic(method: "release" | "log") { try { return client.query() } finally { lease[method]() } }
async function ambiguous() { try { return rebuild() } finally { await lease.close() } }
async function awaited() { try { return await rebuild() } finally { await lease.release() } }
async function scopedAwaited() { await using handle = await acquire(); return await rebuild() }
async function parenthesized() { try { return (await rebuild()) } finally { client.release() } }
async function cleanupReturn() { try { return 1 } finally { client.release(); return rebuild() } }
async function laterUsing() { if (client) return rebuild(); await using handle = await acquire() }
async function* generator() { try { return rebuild() } finally { client.release() } }
function nonAsync() { try { return rebuild() } finally { client.release() } }
async function nested() { await using handle = await acquire(); async function inner() { return rebuild() } }
async function unrelated() { try { return rebuild() } finally { lease.log() } }
async function nestedCleanup() { try { return rebuild() } finally { const later = () => lease.release() } }
async function pastScope() { { await using handle = await acquire(); } return rebuild() }
async function fulfilled() { try { return Promise.resolve(1) } finally { await lease.release() } }
async function settled() { const work = rebuild(); await work; try { return work } finally { await lease.release() } }
async function syncValue() { try { return 42 } finally { await lease.release() } }
async function passthrough() { try { return rebuild() } catch (error) { throw error } }
async function asserted() { try { return rebuild() } catch (error) { throw (error as Error)! } }
async function satisfies() { try { return rebuild() } catch (error) { throw error satisfies unknown } }
async function transformed() { try { return rebuild() } catch (error) { throw (error as Error).message } }
async function rewrap() { try { return rebuild() } catch (error) { throw new Error("failed", { cause: error }) } }
async function diagnostic() { try { return rebuild() } catch (error) { lease.log(); throw error } }
async function outerHandler() { try { try { return rebuild() } catch (error) { throw error } } catch { return 0 } }
async function stillCloses() { try { return rebuild() } catch (error) { throw error } finally { await lease.close() } }
async function guardedRead() {
  const fallback = () => 0;
  try { return await rebuild() } catch { return fallback() }
}
async function riskyRead() { try { return rebuild() } catch { return 0 } }
async function rethrowRead() { try { return await rebuild() } catch (error) { throw error } }
async function handled() { try { return guardedRead() } catch { return 0 } }
async function earlyRelease() { try { return guardedRead() } catch { return 0 } finally { lease.release() } }
async function nestedRisk() { try { return riskyRead() } catch { return 0 } }
async function rethrown() { try { return rethrowRead() } catch { return 0 } }
async function badDefault(value: any = JSON.parse("{")) { try { return await rebuild() } catch { return 0 } }
async function defaults() { try { return badDefault() } catch { return 0 } }
`
	project := testprogram.New(t, map[string]string{"locks.ts": source})
	file := project.File(t, "locks.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		owner := tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration)
		name := owner.Name().Text()
		if report.ContextualReason != "" {
			name += " (contextual)"
		}
		got = append(got, name)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsReturnStatement(node) {
			CheckPromiseReturnEscapesCatch(node, context)
		}
	}
	want := []string{
		"guarded", "scoped (contextual)", "database", "indexed", "both", "ambiguous (contextual)",
		"transformed", "rewrap", "diagnostic", "outerHandler", "stillCloses (contextual)",
		"riskyRead", "handled (contextual)", "earlyRelease", "nestedRisk", "rethrown", "defaults",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestReturnedPromiseBeforeSynchronousDisposal(t *testing.T) {
	const source = `
class Lease {
  closed = false;
  [Symbol.dispose]() { this.closed = true }
  async read() {
    await Promise.resolve();
    if (this.closed) throw new Error("closed");
    return 1;
  }
  async unrelated() { await Promise.resolve(); return 1 }
  async initialized() {
    const value = await Promise.resolve(1);
    if (this.closed) throw new Error("closed");
    return value;
  }
  async snapshot() { const closed = await Promise.resolve(this.closed); return closed }
  async conditional(wait = false) { const value = wait ? await Promise.resolve(1) : 0; return this.closed || value }
  async early() { const closed = this.closed; await Promise.resolve(); return closed }
  async delayed() { await Promise.resolve(); return () => this.closed }
  async terminal() { await Promise.resolve(); return 1; return this.closed }
  forward() { return Promise.resolve(1) }
}
declare const other: Lease;
async function direct() { using lease = new Lease(); return lease.read() }
async function indexed() { using lease = new Lease(); if (other) return lease["read"]() }
async function initialized() { using lease = new Lease(); return lease.initialized() }
async function waited() { using lease = new Lease(); return await lease.initialized() }
async function snapshot() { using lease = new Lease(); return lease.snapshot() }
async function conditional() { using lease = new Lease(); return lease.conditional() }
async function awaited() { using lease = new Lease(); return await lease.read() }
async function consumed() { using lease = new Lease(); const task = lease.read(); await task; return task }
async function shadowed() { using lease = new Lease(); { const lease = other; return lease.read() } }
async function different() { using lease = new Lease(); return other.read() }
async function expired() { { using lease = new Lease(); } return other.read() }
async function plain() { const lease = new Lease(); return lease.read() }
async function unrelated() { using lease = new Lease(); return lease.unrelated() }
async function early() { using lease = new Lease(); return lease.early() }
async function delayed() { using lease = new Lease(); return lease.delayed() }
async function terminal() { using lease = new Lease(); return lease.terminal() }
async function forwarded() { using lease = new Lease(); return lease.forward() }
async function nested() { using lease = new Lease(); async function later() { return lease.read() } }
`
	project := testprogram.New(t, map[string]string{"lease.ts": source})
	file := project.File(t, "lease.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		context.Scan.ProofOnlyRules = map[string]bool{promiseReturnRuleID: proofOnly}
		var got []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.ContextualReason == "" || report.Details != nil {
				t.Error("synchronous disposal must stay contextual")
			}
			got = append(got, tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text())
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsReturnStatement(node) {
				CheckPromiseReturnEscapesCatch(node, context)
			}
		}
		want := []string{"direct", "indexed", "initialized"}
		if proofOnly {
			want = nil
		}
		if !slices.Equal(got, want) {
			t.Fatalf("proofOnly=%t got %q, want %q", proofOnly, got, want)
		}
	}
}

func TestReturnedPromiseAdoptsRejection(t *testing.T) {
	const filename = "/promises.ts"
	const source = `
declare function load(): Promise<number>;
declare const customPromise: PromiseConstructor;
declare function schedule(callback: () => void): void;
async function run(pick: string) {
  try {
    switch (pick) {
      case "reject": return new Promise(resolve => resolve(Promise.reject("failed")));
      case "forward": return new Promise(function (done) { done(load()); });
      case "await": return await new Promise(resolve => resolve(Promise.reject("handled")));
      case "literal": return new Promise(resolve => resolve(1));
      case "fulfilled": return new Promise(resolve => resolve(Promise.resolve(1)));
      case "bracket": return Promise["resolve"](1);
      case "wrapped": return (Promise.resolve)(true as const);
      case "bracketAdopts": return Promise["resolve"](load());
      case "customResolve": {
        const Promise = customPromise;
        return Promise["resolve"](1);
      }
      case "timer": return new Promise<void>(resolve => schedule(() => resolve()));
      case "shadow": return new Promise(resolve => {
        { const resolve = (value: Promise<number>) => value; resolve(load()); }
        resolve(1);
      });
      case "other": return new Promise(resolve => { void load(); resolve(1); });
      case "settled": return new Promise(resolve => { resolve(1); resolve(load()); });
      case "after": return new Promise(resolve => { resolve(1); throw Error(); });
      case "adopted": return new Promise(resolve => { resolve(load()); resolve(1); });
      case "branch": return new Promise(resolve => {
        if (pick.length) resolve(1); else resolve(load());
      });
      case "either": return new Promise(resolve => {
        if (pick.length) resolve(1); else resolve(2);
      });
      case "custom": return new Promise(resolve => {
        const Promise = { reject: () => 1 };
        resolve(Promise.reject());
      });
      case "local": {
        const Promise: PromiseConstructor = customPromise;
        return new Promise(resolve => resolve(load()));
      }
      case "throw": return new Promise(() => { throw Error(); });
      case "explicit": return new Promise((resolve, reject) => reject());
    }
  } catch { return 0; }
}`
	files := bundled.WrapFS(vfstest.FromMap(map[string]string{filename: source}, true))
	options := &core.CompilerOptions{Target: core.ScriptTargetES2022, Lib: []string{"lib.es2022.d.ts"}}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", files, bundled.LibPath(), nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	job := &rule.Program{TS: program, Checker: typeChecker, Options: options, FS: files}
	context := rule.NewContext(nil, job, program.GetSourceFile(filename), "rel")
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		parent := report.Node.Parent
		if parent.Kind == ast.KindBlock {
			parent = parent.Parent
		}
		got = append(got, parent.Expression().Text())
	}
	for _, node := range tsx.Preorder(context.File) {
		if node.Kind == ast.KindReturnStatement {
			CheckPromiseReturnEscapesCatch(node, context)
		}
	}
	if want := []string{"reject", "forward", "bracketAdopts", "customResolve", "adopted", "branch", "throw", "explicit"}; !slices.Equal(got, want) {
		t.Fatalf("reported %q, want %q", got, want)
	}
}
