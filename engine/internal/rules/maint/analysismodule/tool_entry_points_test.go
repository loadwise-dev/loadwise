package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// The entry point cases.

func TestRunfileDenoCommands(t *testing.T) {
	const config = "app/runfile.toml"
	files := []string{"app/jobs/task.ts", "app/jobs/unused.ts", "jobs/task.ts", "app/jobs/task.js"}
	inventory := append([]string{config}, files...)
	contents := map[string]string{config: `[docs]
description = """
[example]
cmd = "deno run jobs/unused.ts"
"""
[publish]
alias = "pub"
cmd = "deno run --allow-all jobs/task.ts"
[example]
description = "deno run jobs/unused.ts"
# cmd = "deno run jobs/unused.ts"
`}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	contents[config] = "[task]\ncmd = 'deno run ./jobs/task.ts'"
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	for _, command := range []string{"deno run ../jobs/task.ts", "deno run --config jobs/task.ts", "echo deno run jobs/task.ts",
		"deno run jobs/task.ts && echo done", "deno run jobs/$target.ts", "deno run jobs/task.ts\"\ndir = \"..",
		"echo unused\"\ncmd = \"deno run jobs/task.ts"} {
		contents[config] = "[task]\ncmd = \"" + command + "\""
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	}
}

func TestAdjacentMochaShellSpec(t *testing.T) {
	const launcher = "db/vendor/test.sh"
	files := []string{"db/vendor/test.js", "db/vendor/unused.js"}
	inventory := append([]string{launcher}, files...)
	contents := map[string]string{launcher: "#!/bin/bash\nexport MODE=ci\nnpx mocha ./test.js\n"}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	for _, script := range []string{"# npx mocha ./test.js", "echo mocha ./test.js", "cd ..\nnpx mocha ./test.js",
		"cat <<EOF\nnpx mocha ./test.js\nEOF", "mocha ./other.js", "echo '\nmocha ./test.js\n'", "exit 0\nmocha ./test.js"} {
		contents[launcher] = script
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	}
	contents[launcher] = "mocha ./test.js"
	// The working directory is ambiguous if a root file also fits the command.
	assertEntryPoints(t, "/project", contents, append(inventory, "test.js"), append(files, "test.js"), nil, files)
}

func TestSpectralFunctions(t *testing.T) {
	const config = "api/.spectral.yaml"
	files := []string{"api/validators/checkVerb.js", "api/validators/stale.js", "api/validators/checkVerb.ts", "validators/checkVerb.js"}
	inventory := append([]string{config}, files...)
	contents := map[string]string{config: "extends: [[spectral:oas, all]]\nfunctionsDir: './validators'\nfunctions: [checkVerb]\n"}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	for _, invalid := range []string{"functionsDir: './validators'\n# functions: [checkVerb]",
		"functionsDir: './validators'\nfunctions: [../validators/checkVerb]", "functionsDir: '../validators'\nfunctions: [checkVerb]"} {
		contents[config] = invalid
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	}
}

func TestReactScriptsTestSetup(t *testing.T) {
	const manifest = "web/package.json"
	files := []string{"web/src/setupTests.ts", "web/src/setupTests.tsx", "web/src/lib/setupTests.ts", "other/src/setupTests.ts"}
	inventory := append([]string{manifest}, files...)
	const app = `{"dependencies":{"react-scripts":"3.4.1"},"scripts":{"test":"react-scripts test"}}`
	contents := map[string]string{manifest: app}
	assertEntryPoints(t, "/project", contents, inventory, files, files[:1], files[1:])
	for _, other := range []string{strings.Replace(app, "scripts test", "scripts build", 1),
		`{"scripts":{"test":"react-scripts test"}}`, `{"devDependencies":{"react-scripts":"5"},"scripts":{"test":"react-scripts test"},"jest":{"setupFilesAfterEnv":[]}}`} {
		contents[manifest] = other
		assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	}
}

func assertEntryPoints(t *testing.T, root string, contents map[string]string, inventory, sourceFiles, entries, others []string) {
	t.Helper()
	files := map[string]string{}
	for name, text := range contents {
		files["/project/"+name] = text
	}
	entryPoints := createEntryPoints(entryPointInput{fileSystem: vfstest.FromMap(files, true), root: root, inventory: inventory, sourceFiles: sourceFiles})
	for _, file := range entries {
		if !entryPoints.IsEntryPoint(file) {
			t.Errorf("%s is not an entry point", file)
		}
	}
	for _, file := range others {
		if entryPoints.IsEntryPoint(file) {
			t.Errorf("%s is an entry point", file)
		}
	}
}

func TestFilesNamedByToolConfigsFolderReadsAndPlaceholdersAreEntryPoints(t *testing.T) {
	files := []string{"vitest.config.ts", "rollup.config.js", "it/global.ts", "it/setup.ts", "guest/index.ts",
		"src/read.ts", "data/static/fixes/one.ts", "src/empty.ts", "src/dead.ts"}
	assertEntryPoints(t, "/project", map[string]string{
		"package.json":             `{"name":"app"}`,
		"vitest.config.ts":         `export default { test: { globalSetup: ["./it/global.ts"], setupFiles: "./it/setup.ts" } };`,
		"it/global.ts":             "export default function g() {}",
		"it/setup.ts":              "export const s = 1;",
		"rollup.config.js":         "export default { input: 'guest/index.ts' };",
		"guest/index.ts":           "export const g = 1;",
		"src/read.ts":              "import fs from 'fs'; fs.readFileSync('./data/static/fixes/' + key);",
		"data/static/fixes/one.ts": "export const one = 1;",
		"src/empty.ts":             "// kept for the build\n",
		"src/dead.ts":              "export const dead = 1;",
	}, append([]string{"package.json"}, files...), files,
		[]string{"it/global.ts", "it/setup.ts", "guest/index.ts", "data/static/fixes/one.ts", "src/empty.ts"},
		[]string{"src/dead.ts"})
}

func TestFilesNamedByMochaPackageConfigOrExpressStaticAreEntryPoints(t *testing.T) {
	files := []string{"hooks/register.js", "specs/a/one.js", "src/server.ts", "public/assets/css/theme.ts", "src/dead.ts"}
	assertEntryPoints(t, "/project", map[string]string{
		"package.json":               `{"name":"app","mocha":{"require":["./hooks/register.js"]}}`,
		".mocharc.json":              `{"spec":["specs/**/*.js"]}`,
		"hooks/register.js":          "global.ready = true;",
		"specs/a/one.js":             `it("one", () => {});`,
		"src/server.ts":              "import express from 'express'; express.static('public/assets/css');",
		"public/assets/css/theme.ts": "export const theme = 1;",
		"src/dead.ts":                "export const dead = 1;",
	}, append([]string{"package.json", ".mocharc.json"}, files...), files,
		[]string{"hooks/register.js", "specs/a/one.js", "public/assets/css/theme.ts"}, []string{"src/dead.ts"})
}

func TestMochaSpecsWithBackslashesBracketsBracesAndExclusions(t *testing.T) {
	files := []string{"hooks/batch/probe.js", "hooks/batch/skip.js", "hooks/variants/a.js", "hooks/variants/c.js",
		"hooks/braces/one.js", "hooks/braces/three.js", "posix/suite/run.js", "src/dead.js"}
	contents := map[string]string{
		"package.json": `{"name":"app"}`,
		".mocharc.json": `{"spec":["hooks\\batch\\*.js","!hooks\\batch\\skip.js","hooks\\variants\\[ab].js",` +
			`"hooks\\braces\\{one,two}.js","posix/suite/*.js"]}`,
	}
	for _, file := range files {
		contents[file] = "export const ok = 1;"
	}
	assertEntryPoints(t, "/project", contents, append([]string{"package.json", ".mocharc.json"}, files...), files,
		[]string{"hooks/batch/probe.js", "hooks/variants/a.js", "hooks/braces/one.js", "posix/suite/run.js"},
		[]string{"hooks/batch/skip.js", "hooks/variants/c.js", "hooks/braces/three.js", "src/dead.js"})
}

func TestPnpmWorkspaceListWithBlankLinesStopsAtTheNextKey(t *testing.T) {
	blanks := strings.Repeat("    \n", 40)
	files := []string{"apps/web/src/index.ts", "ignored/pkg/src/index.ts"}
	assertEntryPoints(t, "/project/apps/web", map[string]string{
		"pnpm-workspace.yaml":      "packages:\n  - 'apps/*'\n" + blanks + "catalog:\n  - 'ignored/*'\n",
		"apps/web/package.json":    `{"name":"web","main":"src/index.ts"}`,
		"apps/web/src/index.ts":    "export const web = 1;",
		"ignored/pkg/package.json": `{"name":"ignored","main":"src/index.ts"}`,
		"ignored/pkg/src/index.ts": "export const ignored = 1;",
	}, append([]string{"apps/web/package.json"}, files...), files,
		[]string{"apps/web/src/index.ts"}, []string{"ignored/pkg/src/index.ts"})
}
