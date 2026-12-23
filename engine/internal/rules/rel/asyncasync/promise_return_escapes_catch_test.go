package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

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
      case "timer": return new Promise<void>(resolve => schedule(() => resolve()));
      case "shadow": return new Promise(resolve => {
        { const resolve = (value: Promise<number>) => value; resolve(load()); }
        resolve(1);
      });
      case "other": return new Promise(resolve => { void load(); resolve(1); });
      case "settled": return new Promise(resolve => { resolve(1); resolve(load()); });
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
	if want := []string{"reject", "forward", "throw", "explicit"}; !slices.Equal(got, want) {
		t.Fatalf("reported %q, want %q", got, want)
	}
}
