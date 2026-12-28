package coreresource

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func pipeReasons(t *testing.T, target string, files map[string]string) []string {
	t.Helper()
	project := testprogram.New(t, files)
	file := project.File(t, target)
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var reasons []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reasons = append(reasons, report.ContextualReason)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			checkPipe(node, context)
		}
	}
	return reasons
}

func TestStreamPipeInUnreferencedExport(t *testing.T) {
	const handlerFile = `import fs from "node:fs";
export function registerMediaRoutes(app: any) {
  app.get("/video", (req: any, res: any) => {
    fs.createReadStream(req.query.path).pipe(res);
  });
}
`
	const appPkg = `{"name":"my-app","version":"1.0.0"}`
	const libPkg = `{"name":"my-lib","version":"1.0.0","main":"dist/index.js"}`

	for _, tc := range []struct {
		name     string
		files    map[string]string
		wantHide bool
	}{
		{
			name: "unreferenced export in app package",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile,
				"src/main.ts":   `export const started = true;`,
			},
			wantHide: true,
		},
		{
			name: "unreferenced export in library package stays visible",
			files: map[string]string{
				"package.json":  libPkg,
				"src/unused.ts": handlerFile,
				"src/main.ts":   `export const started = true;`,
			},
			wantHide: false,
		},
		{
			name: "imported and called export stays visible",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile,
				"src/main.ts":   `import { registerMediaRoutes } from "./unused"; registerMediaRoutes({});`,
			},
			wantHide: false,
		},
		{
			name: "namespace imported module stays visible",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile,
				"src/main.ts":   `import * as media from "./unused"; export { media };`,
			},
			wantHide: false,
		},
		{
			name: "called inside same file stays visible",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile + "\nregisterMediaRoutes({});\n",
			},
			wantHide: false,
		},
		{
			name: "dynamic import of module stays visible",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile,
				"src/main.ts":   `export async function load() { const m = await import("./unused"); Object.values(m).forEach((f: any) => f({})); }`,
			},
			wantHide: false,
		},
		{
			name: "dynamic template import loader stays visible",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile,
				"src/main.ts":   "export async function load(name: string) { return import(`./${name}`); }",
			},
			wantHide: false,
		},
		{
			name: "require of module stays visible",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile,
				"src/main.ts":   `declare function require(id: string): any; export const m = require("./unused");`,
			},
			wantHide: false,
		},
		{
			name: "unrelated literal require still hides",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile,
				"src/main.ts":   `declare function require(id: string): any; export const fs = require("node:fs");`,
			},
			wantHide: true,
		},
		{
			name: "single-file program keeps export visible",
			files: map[string]string{
				"package.json":  appPkg,
				"src/unused.ts": handlerFile,
			},
			wantHide: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reasons := pipeReasons(t, "src/unused.ts", tc.files)
			if len(reasons) != 1 {
				t.Fatalf("got %d findings, want 1 (%v)", len(reasons), reasons)
			}
			gotHide := strings.Contains(reasons[0], "never imported or called")
			if gotHide != tc.wantHide {
				t.Errorf("got contextualReason=%q (hide=%v), want hide=%v", reasons[0], gotHide, tc.wantHide)
			}
		})
	}
}
