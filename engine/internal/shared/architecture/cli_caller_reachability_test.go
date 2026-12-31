package architecture

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFindPackageRootKeepsDirectoryBoundary(t *testing.T) {
	files := vfstest.FromMap(map[string]string{
		"/repo/app-2/package.json":   "{}",
		"/repo/app/sub/package.json": "{}",
	}, true)
	if got := findPackageRoot(files, "/repo/app-2/src/main.ts", "/repo/app"); got != "/repo/app" {
		t.Errorf("package outside scan root: %q", got)
	}
	if got := findPackageRoot(files, "/repo/app/sub/src/main.ts", "/repo/app"); got != "/repo/app/sub" {
		t.Errorf("missed nested package: %q", got)
	}
}

// graphScanFS counts tsconfig reads: every graph build reads the package's tsconfig once.
type graphScanFS struct {
	vfs.FS
	scan        *rule.Scan
	configReads *atomic.Int32
}

func (files graphScanFS) LoadwiseScan() *rule.Scan { return files.scan }

func (files graphScanFS) ReadFile(path string) (string, bool) {
	if strings.HasSuffix(path, "/tsconfig.json") {
		files.configReads.Add(1)
	}
	return files.FS.ReadFile(path)
}

// The programs of a scan reach a package's graph together; only one of them may build it.
func TestPackageImportGraphBuildsOncePerScanUnderConcurrentCallers(test *testing.T) {
	const callerCount = 16
	files := graphScanFS{
		FS: vfstest.FromMap(map[string]string{
			"/proj/tsconfig.json":  `{"compilerOptions":{"paths":{"@app/*":["./src/*"]}}}`,
			"/proj/src/helper.ts":  "export function run() {}",
			"/proj/scripts/job.ts": "import { run } from '@app/helper'; run()",
		}, true),
		scan:        &rule.Scan{CurrentDirectory: "/proj"},
		configReads: &atomic.Int32{},
	}
	var scanResolver model.SpecifierResolver = func(string, string, *ast.Node, func(model.UnscannedLocation)) (string, bool) {
		return "", false
	}
	graphs := make([]*packageImportGraph, callerCount)
	var callers sync.WaitGroup
	for index := range callerCount {
		callers.Go(func() { graphs[index] = getPackageImportGraph(files, "/proj", scanResolver) })
	}
	callers.Wait()
	if reads := files.configReads.Load(); reads != 1 {
		test.Fatalf("graph builds = %d, want 1", reads)
	}
	for _, graph := range graphs {
		if graph != graphs[0] {
			test.Fatalf("callers received different graphs")
		}
	}
	if importers := graphs[0].importersByTarget[system.FileKey("/proj/src/helper.ts")]; len(importers) != 1 {
		test.Fatalf("importers of helper.ts = %v, want scripts/job.ts", importers)
	}
}

// The parallel build resolves aliases from every worker at once; the edges must keep the walk's file order.
func TestPackageImportGraphResolvesAliasesInParallel(test *testing.T) {
	const importerCount = 48
	sources := map[string]string{
		"/proj/tsconfig.json":   `{"compilerOptions":{"paths":{"@app/*":["./src/*"]}}}`,
		"/proj/src/shared.ts":   "export const shared = 1",
		"/proj/scripts/tool.ts": "#!/usr/bin/env node\nimport { shared } from '@app/shared'",
	}
	for index := range importerCount {
		sources[fmt.Sprintf("/proj/src/feature%02d.ts", index)] =
			fmt.Sprintf("import { shared } from '@app/shared'\nimport missing from '@app/missing%02d'\nimport react from 'react'", index)
	}
	fileSystem := vfstest.FromMap(sources, true)
	expected := []string{}
	for _, filePath := range collectPackageSources(fileSystem, "/proj") {
		if key := system.FileKey(filePath); key != system.FileKey("/proj/src/shared.ts") {
			expected = append(expected, key)
		}
	}
	for range 5 {
		graph := buildPackageImportGraph(fileSystem, "/proj")
		importers := graph.importersByTarget[system.FileKey("/proj/src/shared.ts")]
		if !reflect.DeepEqual(importers, expected) {
			test.Fatalf("importers of shared.ts = %v, want %v", importers, expected)
		}
		if !graph.cliEntrypoints[system.FileKey("/proj/scripts/tool.ts")] || len(graph.cliEntrypoints) != 1 {
			test.Fatalf("CLI entrypoints = %v, want only scripts/tool.ts", graph.cliEntrypoints)
		}
	}
}

func TestCliHelperReachabilityThroughBaseURL(test *testing.T) {
	const helper = "src/helper.ts"
	source := parseCase(helper, "export function run() {}")
	for _, scenario := range []struct {
		name      string
		options   string
		specifier string
		cliOnly   bool
	}{
		{"unresolved import", `{}`, "helper", true},
		{"baseUrl only", `{"baseUrl":"src"}`, "helper", false},
		{"paths relative to baseUrl", `{"baseUrl":"src","paths":{"@app/*":["*"]}}`, "@app/helper", false},
		{"paths relative to config", `{"paths":{"@app/*":["./src/*"]}}`, "@app/helper", false},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			files := vfstest.FromMap(map[string]string{
				"/proj/tsconfig.json":  `{"compilerOptions":` + scenario.options + `}`,
				"/proj/" + helper:      source.Text(),
				"/proj/scripts/job.ts": "import { run } from '../src/helper'; run()",
				"/proj/server.ts":      "import { run } from '" + scenario.specifier + "'; run()",
			}, true)
			if result := IsCliOnlyReachableHelper(files, source, helper, nil); result != scenario.cliOnly {
				test.Fatalf("CLI-only reachability = %v, want %v", result, scenario.cliOnly)
			}
		})
	}
}

func TestImportedFilesScanner(test *testing.T) {
	cases := []struct {
		name string
		file string
		text string
		want []string
	}{
		{
			name: "no keywords fast path",
			file: "a.ts",
			text: "const x = 1 + 2; console.log(x);",
			want: nil,
		},
		{
			name: "static side-effect type imports and export-from",
			file: "a.ts",
			text: `
				import "side-effect";
				import a, { b, c as d } from "./mod";
				import type { T } from "./types";
				import * as ns from "./ns";
				export { b, c as e } from "./reexport";
				export type { T as U } from "./reexport-types";
				export * from "./all";
				export * as sub from "./sub";
				export const obj = { from: "not-an-import" };
			`,
			want: []string{"side-effect", "./mod", "./types", "./ns", "./reexport", "./reexport-types", "./all", "./sub"},
		},
		{
			name: "import-equals dynamic import import-type require define",
			file: "a.ts",
			text: `
				import x = require("./eq");
				const d = import("./dyn");
				type Ty = import("./ty").Foo;
				const r1 = require("./req1");
				const r2 = module.require("./req2");
				const r3 = obj?.require("./skip-optional");
				const r4 = require<string>("./skip-generic");
				define(["./amd1", "./amd2"], () => {});
				define("named", ["./amd3"], () => {});
				const s = ` + "`import \"fake\" ${require('./real-in-tpl')} export { a } from \"fake2\"`" + `;
				// import "commented"
				/* export * from "block-commented" */
			`,
			want: []string{"./eq", "./dyn", "./ty", "./req1", "./req2", "./amd1", "./amd2", "./amd3", "./real-in-tpl"},
		},
	}
	for _, tc := range cases {
		test.Run(tc.name, func(test *testing.T) {
			got := importedFiles(tc.file, tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				test.Fatalf("importedFiles(%s) = %#v, want %#v", tc.file, got, tc.want)
			}
		})
	}
}
