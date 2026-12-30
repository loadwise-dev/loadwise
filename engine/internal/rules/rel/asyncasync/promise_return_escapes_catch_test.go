package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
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
		"guarded", "scoped (contextual)", "database", "indexed", "ambiguous (contextual)",
		"rewrap", "diagnostic", "outerHandler", "stillCloses (contextual)",
		"riskyRead", "handled (contextual)", "earlyRelease", "nestedRisk", "rethrown", "defaults",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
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
