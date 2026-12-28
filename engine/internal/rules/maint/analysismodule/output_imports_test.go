package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestImportsOfTypeScriptOutput(t *testing.T) {
	const app = "pkg/demo/test.mjs"
	const entry = "pkg/src/entry/index.ts"
	const leaf = "pkg/src/values.ts"
	const emitting = `{"compilerOptions":{"rootDir":".","outDir":"dist"},"include":["src/**/*.ts"]}`
	const namespace = "import * as api from '../dist/src/entry/index.js'; api.read()"
	const expo = `{"extends":"expo-module-scripts/tsconfig.base","compilerOptions":{"outDir":"build"},"include":["./src"]}`
	for _, example := range []struct {
		code, config string
		want         []string
	}{
		{namespace, emitting, nil},
		{"import { read } from 'lib/build/entry'", expo, []string{"stale"}},
		{"import { read } from 'other/build/entry'", expo, []string{"read", "stale"}},
		{"import { read } from '../build/entry'", expo, []string{"read", "stale"}},
		{"import { read } from '../dist/src/entry/index.js'", emitting, []string{"stale"}},
		{"import { read } from 'lib/build/entry'", `{"compilerOptions":{"rootDir":"src","outDir":"build"},"include":["./src"]}`, []string{"stale"}},
		{"import * as api from 'other/build/entry'", `{"compilerOptions":{"rootDir":"src","outDir":"build"},"include":["./src"]}`, []string{"read", "stale"}},
		{namespace, `{"compilerOptions":{"rootDir":".","outDir":"dist","noEmit":true}}`, []string{"read", "stale"}},
		{namespace, `{"compilerOptions":{"rootDir":".","outDir":"dist","emitDeclarationOnly":true}}`, []string{"read", "stale"}},
		{namespace, `{"compilerOptions":{"rootDir":".","outDir":"dist"},"exclude":["src/entry"]}`, []string{"read", "stale"}},
		{namespace, `{"compilerOptions":{"rootDir":".","outDir":"dist"},"include":["other"]}`, []string{"read", "stale"}},
		{namespace, `{"extends":"./base.json","compilerOptions":{"rootDir":".","outDir":"dist"}}`, []string{"read", "stale"}},
		{"export * from '../dist/src/entry/index.js'", emitting, []string{"read", "stale"}},
	} {
		files := projectFiles{jsFiles: []string{app, entry, leaf}, inventory: []string{app, entry, leaf, "pkg/tsconfig.main.json", "pkg/package.json", "pkg/demo/package.json"}}
		sources := map[string]string{
			"/repo/pkg/base.json":          `{"compilerOptions":{"noEmit":true}}`,
			"/repo/pkg/package.json":       `{"name":"lib","main":"build/index.js"}`,
			"/repo/pkg/demo/package.json":  `{"dependencies":{"lib":"link:../","other":"link:../"}}`,
			"/repo/pkg/tsconfig.main.json": example.config,
			"/repo/" + app:                 example.code,
			"/repo/" + entry:               "export * from '../values.js'",
			"/repo/" + leaf:                "export const read = () => 1; export const stale = 2",
		}
		fs := vfstest.FromMap(sources, true)
		resolve := maintinputs.CreateResolver(fs, "/repo", files.jsFiles, nil, nil)
		project := scannedProject{root: "/repo", fileSystem: fs}
		input := rootunused.UnusedModulesInput{Files: files.jsFiles, IsEntryPoint: func(file string) bool { return file == app }, IsToolingFile: func(string) bool { return false }}
		for _, file := range files.jsFiles {
			input.Usages = append(input.Usages, collectModuleUsage(createSourceFile("/repo/"+file, sources["/repo/"+file]), file, resolve))
		}
		var unused []string
		for _, finding := range checkUnusedModules(project, files, model.ScanOptions{}, func() componentImports { return componentImports{} }, input) {
			if finding.RuleID() == "unused-export" {
				unused = append(unused, finding.String("exportName"))
			} else if len(example.want) < 2 {
				t.Errorf("%s: unexpected %s for %s", example.code, finding.RuleID(), finding.File())
			}
		}
		if !slices.Equal(unused, example.want) {
			t.Errorf("%s %s: got %q, want %q", example.code, example.config, unused, example.want)
		}
	}
}
