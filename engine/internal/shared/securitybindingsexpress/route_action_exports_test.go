package securitybindingsexpress

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRouteExportsAndForwardedExport(t *testing.T) {
	files := map[string]string{
		"/repo/route.ts": `export * from './inner';
export * from './conflict-a';
export * from './conflict-b';
export * from './missing-module';
export function first() {}
export default function named() {}
export const second = 1, third = () => 2;
export { first as renamed, type Skipped };
export type { Gone } from './inner';
const local = 1;
export default class {}
`,
		"/repo/inner.ts":      "export function action() { return 1; }\nexport * from './deeper';\n",
		"/repo/deeper.ts":     "export const loader = () => 1;\n",
		"/repo/conflict-a.ts": "export function shared() { return 1; }\n",
		"/repo/conflict-b.ts": "export function shared() { return 2; }\n",
	}
	fileSystem := bundled.WrapFS(vfstest.FromMap(files, true))
	options := &core.CompilerOptions{Lib: []string{"lib.es2022.d.ts"}, StrictNullChecks: core.TSTrue}
	roots := []string{"/repo/route.ts", "/repo/inner.ts", "/repo/deeper.ts", "/repo/conflict-a.ts", "/repo/conflict-b.ts"}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, roots, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"}),
		Host:           compiler.NewCompilerHost("/repo", fileSystem, bundled.LibPath(), nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	route := program.GetSourceFile("/repo/route.ts")

	exports := RouteExports(route)
	if want := []string{"first", "default", "second", "third", "renamed"}; !slices.Equal(exports.Keys(), want) {
		t.Errorf("RouteExports keys = %v, want %v", exports.Keys(), want)
	}
	// The default export is anchored at the function name; a type-only specifier and `export *` add nothing.
	if value, _ := exports.Get("default"); value == nil || value.Text() != "named" {
		t.Errorf("default export = %v", value)
	}

	action := ForwardedExport(route, "action", typeChecker, nil, nil)
	if action == nil || tsx.Text(route, action.Anchor) != "export * from './inner';" || action.Value.Text() != "action" {
		t.Errorf("ForwardedExport(action) = %+v", action)
	}
	if loader := ForwardedExport(route, "loader", typeChecker, nil, nil); loader == nil || loader.Value.Text() != "loader" || tsx.Text(route, loader.Anchor) != "export * from './inner';" {
		t.Errorf("ForwardedExport(loader) = %+v", loader)
	}
	if shared := ForwardedExport(route, "shared", typeChecker, nil, nil); shared != nil {
		t.Errorf("ForwardedExport(shared) = %+v, want nil for two different values", shared)
	}
	if missing := ForwardedExport(route, "absent", typeChecker, nil, nil); missing != nil {
		t.Errorf("ForwardedExport(absent) = %+v, want nil", missing)
	}
}
