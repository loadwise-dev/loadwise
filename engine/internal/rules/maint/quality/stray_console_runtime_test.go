package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// strayConsoleReason scans one file of a project and returns the reason of its only finding.
func strayConsoleReason(t *testing.T, name string, project map[string]string, file string) string {
	t.Helper()
	files := vfstest.FromMap(project, true)
	path := "/repo/" + file
	got := CheckStrayConsole(files, parseTypeScript(project[path], path), file, ConsolePolicy{Options: &core.CompilerOptions{}})
	if len(got) != 1 {
		t.Errorf("%s: got %d findings, want 1", name, len(got))
		return ""
	}
	return got[0].String("contextualReason")
}

func TestStrayConsoleInAGuardedEntry(t *testing.T) {
	const main = "async function main() {} "
	for _, sample := range []struct{ name, code, reason string }{
		{"in a block", main + "if (require.main === module) { main().catch((e) => console.error(e)); }", guardedEntryReason},
		{"without a block", main + "if (import.meta.main) main().catch((e) => console.error(e));", guardedEntryReason},
		{"main as a constant", "const main = async () => {}; if (require.main === module) { void main().catch((e) => { console.error(e); process.exitCode = 1; }); }", guardedEntryReason},
		{"other guard", main + "if (enabled) { main().catch((e) => console.error(e)); }", ""},
		{"progress", main + "if (require.main === module) { console.error('starting'); main(); }", ""},
		{"printed result", main + "if (require.main === module) { main().catch((e) => console.log(e)); }", ""},
		{"inside a function", main + "function run() { if (require.main === module) { main().catch((e) => console.error(e)); } }", ""},
		{"imported step", "import { warm } from './cache'; " + main + "if (require.main === module) { warm().catch((e) => console.error(e)); main(); }", ""},
	} {
		project := map[string]string{
			"/repo/package.json":  `{"dependencies":{"express":"4","pino":"9"}}`,
			"/repo/src/worker.ts": "import 'node:http';\n" + sample.code,
		}
		if reason := strayConsoleReason(t, sample.name, project, "src/worker.ts"); reason != sample.reason {
			t.Errorf("%s: reason = %q, want %q", sample.name, reason, sample.reason)
		}
	}
}

// Each of these prints a value while serving or running a job, whatever the file imports or exports.
func TestStrayConsoleKeepsLeftoverDebugLines(t *testing.T) {
	for _, sample := range []struct{ name, file, code string }{
		{"Lambda handler", "lambda/index.ts", "import type { Handler } from 'aws-lambda'; export const handler: Handler = async (event) => { console.log('here', event.body); };"},
		{"command with options", "src/run.mjs", "import { parseArgs } from 'node:util'; export async function main() { const { values } = parseArgs({}); console.log('here', values.token); await consumeForever(values); }"},
		{"progress library in a job", "src/deploy.ts", "import ora from 'ora'; export async function deploy(job) { ora().start(); console.log('deploy', job.token); }"},
		{"packaging types in a handler", "src/updates.ts", "import type { UpdateInfo } from 'electron-builder'; export async function updates(request) { console.log(request.body); }"},
	} {
		project := map[string]string{
			"/repo/package.json":   `{"dependencies":{"express":"4","pino":"9"}}`,
			"/repo/" + sample.file: "import 'node:http';\n" + sample.code,
		}
		if reason := strayConsoleReason(t, sample.name, project, sample.file); reason != "" {
			t.Errorf("%s: reason = %q, want none", sample.name, reason)
		}
	}
}

func TestStrayConsoleKeepsRequestBodyBehindALevelFilter(t *testing.T) {
	project := map[string]string{
		"/repo/package.json":  `{"dependencies":{"express":"4","pino":"9"}}`,
		"/repo/src/setup.ts":  "export function setUp() { globalThis.console.debug = level <= LEVELS.DEBUG ? console.debug : () => {}; }",
		"/repo/src/index.ts":  "import { setUp } from './setup'; import './orders'; setUp();",
		"/repo/src/orders.ts": "import 'node:http';\nexport function save(request) { console.debug(request.body); }",
	}
	if reason := strayConsoleReason(t, "level filter", project, "src/orders.ts"); reason != "" {
		t.Errorf("reason = %q, want none", reason)
	}
}
