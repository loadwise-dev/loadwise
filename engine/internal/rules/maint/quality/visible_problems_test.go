package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFocusRequestedInTheSameFileStaysVisible(t *testing.T) {
	files := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	for _, source := range []string{
		"function check(name, run, only) { if (only) test.only(name, run); else test(name, run); }\ncheck('adds', run, true);",
		"function check(name, run, mode) { if (mode === 'only') test.only(name, run); }\n[['adds', 'only']].forEach(([name, mode]) => check(name, run, mode));",
	} {
		findings := CheckTypeSafetyHygiene(files, parseTypeScript(source, "/project/test/helpers.ts"), "test/helpers.ts")
		if len(findings) != 1 || findings[0].RuleID() != "focused-test-committed" || findings[0].String("contextualReason") != "" {
			t.Errorf("%s: got %v, want one visible focused test", source, findings)
		}
	}
}

func TestCommentAboutTheProgramIsNoSuppressionReason(t *testing.T) {
	const directive = "// @ts-ignore\nform.clicks = 1;"
	expectHygieneLines(t, "ts-suppression-without-reason", map[string][]int{
		"// Clicks are ignored until the form has loaded\n" + directive:         {2},
		"// Suppress errors because the server may be restarting\n" + directive: {2},
	})
}

func TestConsoleOfAServiceStaysVisible(t *testing.T) {
	const path = "/repo/src/route.ts"
	const service = "import 'node:http';\n"
	for _, sample := range []struct{ name, script, code string }{
		{"work failed before the log line", "start", "export async function onFailed(error, job) { try { await queue.markFailed(job.id); logger.error(error); } catch (failure) { console.error(failure); } }"},
		{"environment of an event", "start", "export function hook(event) { if (event.environment === 'test') { console.log('ignored', event.id); } }"},
		{"environment that a caller chose", "start", "export function deploy(project, environment) { if (environment === 'development') { console.log('no approval', project); } }"},
		{"handler that a test script also runs", "test:local", "export const handler = async (event) => { console.log('got', event); };\nfunction init() { connect(); }\ninit();"},
		{"step of a data pipeline", "extract", "async function main() { await pullOrders(); console.log('done'); }\nmain();"},
	} {
		code := service + sample.code
		manifest := `{"dependencies":{"pino":"9","express":"5"},"scripts":{"` + sample.script + `":"node src/route.ts"}}`
		files := vfstest.FromMap(map[string]string{"/repo/package.json": manifest, path: code}, true)
		got := CheckStrayConsole(files, parseTypeScript(code, path), "src/route.ts", ConsolePolicy{Options: &core.CompilerOptions{}})
		if len(got) != 1 {
			t.Errorf("%s: got %d findings, want 1", sample.name, len(got))
			continue
		}
		if reason := got[0].String("contextualReason"); reason != "" {
			t.Errorf("%s: hidden with %q", sample.name, reason)
		}
	}
}
