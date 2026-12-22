package sharedmisc_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// Runtime cases of test/shared/analysis/execution-context.test.ts.

func runtimes(t *testing.T, files map[string]string, adjust ...func(*core.CompilerOptions)) (*testprogram.Project, func(name string, withProgram bool) sharedmisc.ExecutionRuntime) {
	t.Helper()
	project := testprogram.New(t, files, adjust...)
	return project, func(name string, withProgram bool) sharedmisc.ExecutionRuntime {
		program := project.Program
		if !withProgram {
			program = nil
		}
		return sharedmisc.ClassifyExecutionContext(project.FS, project.File(t, name), program).Runtime
	}
}

func TestExecutionContextByPathAndImports(t *testing.T) {
	cases := []struct {
		name, source string
		want         sharedmisc.ExecutionRuntime
	}{
		{"e2e/login.ts", "export const x = 1;", sharedmisc.RuntimeTestFixture},
		{"tools/release.ts", "export const x = 1;", sharedmisc.RuntimeCLITooling},
		{"bin.ts", "#!/usr/bin/env node\nconsole.log(1);", sharedmisc.RuntimeCLITooling},
		{"src/App.tsx", "export const App = () => null;", sharedmisc.RuntimeBrowser},
		{"src/helper.ts", "import { useState } from 'react';", sharedmisc.RuntimeBrowser},
		{"src/server.ts", "import express from 'express';", sharedmisc.RuntimeNodeServer},
		{"src/plain.ts", "export const n = 1;", sharedmisc.RuntimeUnknown},
	}
	files := map[string]string{"package.json": "{}"}
	for _, test := range cases {
		files[test.name] = test.source
	}
	_, runtime := runtimes(t, files)
	for _, test := range cases {
		if got := runtime(test.name, false); got != test.want {
			t.Errorf("%s: %s", test.name, got)
		}
	}
}

func TestExecutionContextFollowsTheOptionsOfEachProgram(t *testing.T) {
	for module, want := range map[core.ModuleKind]sharedmisc.ExecutionRuntime{
		core.ModuleKindESNext: sharedmisc.RuntimeBrowser,
		core.ModuleKindNode18: sharedmisc.RuntimeUnknown,
		core.ModuleKindNode20: sharedmisc.RuntimeUnknown,
	} {
		_, runtime := runtimes(t, map[string]string{"package.json": "{}", "src/plain.ts": "export const n = 1;"},
			func(options *core.CompilerOptions) {
				options.Module, options.Lib, options.Types = module, []string{"lib.dom.d.ts"}, []string{"vite/client"}
				options.ModuleResolution = core.ModuleResolutionKindUnknown
			})
		if got := runtime("src/plain.ts", true); got != want {
			t.Errorf("module %d: %s", module, got)
		}
		if got := runtime("src/plain.ts", false); got != sharedmisc.RuntimeUnknown {
			t.Errorf("module %d without a program: %s", module, got)
		}
	}
}

func TestExecutionContextOfPackagesWithABin(t *testing.T) {
	_, runtime := runtimes(t, map[string]string{
		"package.json":                       `{"bin":{"mycli":"./dist/cli.js"}}`,
		"dist/cli.ts":                        "console.log(1);",
		"packages/my-cli/package.json":       `{"bin":"./dist/index.js"}`,
		"packages/my-cli/src/helper.ts":      "export const x = 1;",
		"packages/server-cli/package.json":   `{"bin":"./dist/index.js","dependencies":{"express":"^4.18.0"}}`,
		"packages/server-cli/src/service.ts": "export const x = 1;",
		"apps/api/package.json":              "{}",
		"apps/api/app/stats/route.ts":        "export async function GET() { return new Response(); }",
	}, func(options *core.CompilerOptions) { options.Lib = []string{"lib.dom.d.ts", "lib.esnext.d.ts"} })
	for _, test := range []struct {
		name        string
		withProgram bool
		want        sharedmisc.ExecutionRuntime
	}{
		{"dist/cli.ts", false, sharedmisc.RuntimeCLITooling},
		{"packages/my-cli/src/helper.ts", false, sharedmisc.RuntimeCLITooling},
		{"packages/server-cli/src/service.ts", false, sharedmisc.RuntimeUnknown},
		{"apps/api/app/stats/route.ts", true, sharedmisc.RuntimeNodeServer},
	} {
		if got := runtime(test.name, test.withProgram); got != test.want {
			t.Errorf("%s: %s", test.name, got)
		}
	}
	if !sharedmisc.IsVendoredMinified("app/assets/vendor/chart/raphael-min.js") || sharedmisc.IsVendoredMinified("src/utils/chart.ts") {
		t.Error("vendored minified paths")
	}
}

// test/shared/analysis/package-profile-cache.test.ts: a script that only names an entry in an environment assignment
// does not run it.
func TestRuntimeScriptAssignmentsExcludeOnlyTheReferencedEntry(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"package.json": `{"scripts":{"build":"node ./scripts/build.ts","seed":"node ./scripts/seed.ts","start":"ENTRY=./scripts/build.ts node app.js"}}`,
		"main.ts":      "export {};",
	})
	for name, tooling := range map[string]bool{"scripts/build.ts": false, "scripts/seed.ts": true} {
		if got := sharedmisc.IsPackageToolingEntry(project.FS, testprogram.Root+"/"+name); got != tooling {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// package-profile-cache.test.ts: each new scan reads the manifests again, so a changed or removed one reclassifies.
func TestEachScanReadsTheManifestsAgain(t *testing.T) {
	const entry = "packages/utilities/src/entry.ts"
	for _, step := range []struct {
		root, nested string
		want         sharedmisc.ExecutionRuntime
	}{
		{`{}`, "", sharedmisc.RuntimeUnknown},
		{`{"dependencies":{"react":"^19.0.0"}}`, "", sharedmisc.RuntimeBrowser},
		{`{"bin":{"tool":"./cli.js"},"dependencies":{"react":"^19.0.0"}}`, "", sharedmisc.RuntimeCLITooling},
		{`{"dependencies":{"react":"^19.0.0"}}`, `{"bin":"./cli.js"}`, sharedmisc.RuntimeCLITooling},
		{`{"dependencies":{"react":"^19.0.0"}}`, "", sharedmisc.RuntimeBrowser},
	} {
		files := map[string]string{"package.json": step.root, entry: "export const entry = 1;"}
		if step.nested != "" {
			files["packages/utilities/package.json"] = step.nested
		}
		_, runtime := runtimes(t, files)
		if got := runtime(entry, false); got != step.want {
			t.Errorf("%s %s: %s", step.root, step.nested, got)
		}
	}
}
