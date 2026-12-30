package quality

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestConsoleIdentifierVariants(t *testing.T) {
	testprogram.IdentifierVariants(t, "console", "{{ref}}.warn('status');", func(t *testing.T, source string) {
		const file = "src/worker.ts"
		if got := countStrayConsole(file, source); got != 1 {
			t.Errorf("global console produced %d findings, want 1", got)
		}
		if got := countStrayConsole(file, "function run(console: any) { "+source+" }"); got != 0 {
			t.Errorf("shadowed console produced %d findings, want 0", got)
		}
	})
}

func TestStrayConsoleStaticMembers(t *testing.T) {
	const file = "src/worker.ts"
	const path = "/repo/" + file
	for _, sample := range []struct {
		statement string
		want      int
	}{
		{"console .warn(value)", 1},
		{"(console.log)(value)", 1},
		{"console?.log(value)", 1},
		{"console.log?.(value)", 1},
		{"(console)['info'](value)", 1},
		{"console?.['debug'](value)", 1},
		{"console[level](value)", 0},
		{"console['time'](value)", 0},
		{"const console = reporter; console['log'](value)", 0},
		{"other.console['log'](value)", 0},
		{"// eslint-disable-next-line no-console\nconsole['log'](value)", 0},
	} {
		text := "import 'node:path'; export function run() {\n" + sample.statement + ";\n}"
		files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), file, ConsolePolicy{})
		if len(got) != sample.want {
			t.Errorf("%s: got %d findings, want %d", sample.statement, len(got), sample.want)
		}
	}
}

func TestStrayConsoleDesktopReporterAndStartup(t *testing.T) {
	const desktop = "desktop/src/"
	const electron = `{"main":"lib/electron-main.js","devDependencies":{"electron":"1"}}`
	const message = "console.log(status);"
	const desktopClass = "export class Settings { update() { console.log(`Applying settings for ${locale}`); } }"
	const reporter = "import type {Reporter} from '@playwright/test/reporter'; "
	const onEnd = "class Summary implements Reporter { async onEnd() { " + message + " } }"
	const banner = "console.info(`[${new Date().toISOString()}] Service ready`);"
	const appImport = "import {app} from 'electron'; "
	const switchLog = "console.log(prefix, `Using mode ${mode}`); "
	const switchCall = "app.commandLine.appendSwitch('mode', mode);"
	for _, sample := range []struct {
		folder, manifest, code string
		contextual             bool
	}{
		{desktop, electron, desktopClass, true},
		{desktop, electron, "class Settings { update() { console.log(data); } }", false},
		{desktop, "{}", desktopClass, false},
		{desktop, `{"dependencies":{"electron":"1","express":"1"}}`, desktopClass, false},
		{"service/src/", electron, desktopClass, false},
		{desktop, electron, "app.get('/', () => { " + message + " });", false},
		{desktop, electron, "class Requests { handle() { console.debug(error); } }", false},
		{"src/", "{}", reporter + onEnd, true},
		{"src/", "{}", "import type {Reporter as Sink} from '@playwright/test/reporter'; class Summary implements Sink { onEnd() { " + message + " } }", true},
		{"src/", "{}", reporter + "class Summary implements Reporter { onEnd() { defer(() => { " + message + " }); } }", false},
		{"src/", "{}", onEnd, false},
		{"src/", "{}", reporter + "class Server { onEnd() { " + message + " } }", false},
		{"src/", "{}", reporter + "class Summary implements Reporter { request() { " + message + " } }", false},
		{"src/", "{}", "if (enabled) { try { " + banner + " } catch {} }", true},
		{"src/", "{}", "app.get('/', () => { " + banner + " });", false},
		{"src/", "{}", "const Date = mock; " + banner, false},
		{"src/", "{}", "import {logger} from './logger'; " + banner, false},
		{"src/", "{}", "console.info(`[${new Date().toISOString()}] ${details}`);", false},
		{"src/", "{}", "console.info('Service ready');", false},
		{"src/", "{}", appImport + "if (mode) {" + switchLog + switchCall + "}", true},
		{"src/", "{}", "import type {app} from 'electron'; " + switchLog + switchCall, false},
		{"src/", "{}", "import {app} from './server'; " + switchLog + switchCall, false},
		{"src/", "{}", appImport + "{const app = fake; " + switchLog + switchCall + "}", false},
		{"src/", "{}", appImport + "function run() {" + switchLog + switchCall + "}", false},
		{"src/", "{}", appImport + "console.log(data); " + switchCall, false},
		{"src/", "{}", appImport + switchLog + "app.commandLine.appendSwitch('file', file);", false},
		{"src/", "{}", "function query_log(sql, args) { if (log_query_enabled) if (!args) console.log(sql); }", true},
		{"src/", "{}", "function query_log(sql, args) { if (log_query_enabled) console.log(sql, args); }", true},
		{"src/", "{}", "function query_log(sql) { console.log(sql); }", false},
		{"src/", "{}", "function query_log(sql) { if (log_other_enabled) console.log(sql); }", false},
		{"src/", "{}", "function query_log(sql) { if (log_query_enabled) return; else console.log(sql); }", false},
		{"src/", "{}", "function query_log(sql) { if (log_query_enabled) console.log('oops', sql); }", false},
		{"src/", "{}", "function query_log(sql) { if (log_query_enabled) later(() => console.log(sql)); }", false},
	} {
		file := sample.folder + "app.ts"
		text := "import 'node:path'; " + sample.code
		manifest := "/repo/" + strings.TrimSuffix(sample.folder, "src/") + "package.json"
		path := "/repo/" + file
		files := vfstest.FromMap(map[string]string{manifest: sample.manifest, path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), file, ConsolePolicy{})
		if len(got) != 1 || (got[0].String("contextualReason") != "") != sample.contextual {
			t.Errorf("%s: got %d findings, want one with contextual=%v", sample.code, len(got), sample.contextual)
		}
	}
}

func TestStrayConsolePortBannerAndSample(t *testing.T) {
	const main = "src/index.ts"
	const serve = "import {serve} from '@hono/node-server'; "
	const launch = "serve({fetch: api.fetch, port});"
	const banner = "console.log(`Listening on port ${port}`); "
	const sample = "cluster-tests/clients/sdk_example/src/main.ts"
	const fixture = "import {equal} from 'node:assert/strict'; export function exercise() { console.log(output); equal(actual, expected); }"
	const divider = "console.log(widths.map(width => '-'.repeat(width)).join('  '));"
	for _, scenario := range []struct {
		file, code string
		contextual bool
	}{
		{main, serve + banner + launch, true},
		{main, "import {serve as start} from '@hono/node-server'; console.log(`Server starting on port ${httpPort}`); start({port: httpPort});", true},
		{main, serve + banner + "serve({port, ...config});", true},
		{main, serve + "console.log(`Listening on port ${port} failed`);" + launch, false},
		{main, "import {serve} from './fake'; " + banner + launch, true},
		{main, serve + "import {logger} from './logger'; " + banner + launch, true},
		{main, serve + banner + "serve({port: other});", true},
		{main, serve + "console.log(request); " + launch, false},
		{main, serve + "api.get('/', () => {" + banner + launch + "});", true},
		{main, serve + banner + "trace(); " + launch, true},
		{sample, fixture, true},
		{sample, "import type {equal} from 'node:assert'; console.log(data);", false},
		{sample, "console.log(data);", false},
		{"services/sdk_example/src/main.ts", fixture, false},
		{"cluster-tests/src/main.ts", fixture, false},
		{main, "function printTable(widths) {" + divider + "}", true},
		{main, "function table(widths) {console.log(widths.map((w) => '-'.repeat(w)).join('  '));}", true},
		{main, "function printTable(rows) { console.log(rows); }", false},
		{main, "function table(widths) { console.log(widths.map(w => payload.repeat(w)).join(' ')); }", false},
		{main, "function request(widths) {" + divider + "}", false},
		{main, "function table(widths) { later(() => {" + divider + "}); }", false},
	} {
		text := "import 'node:http'; " + scenario.code
		path := "/repo/" + scenario.file
		files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), scenario.file, ConsolePolicy{})
		if len(got) != 1 || (got[0].String("contextualReason") != "") != scenario.contextual {
			t.Errorf("%s %s: got %d, want one with contextual=%v", scenario.file, scenario.code, len(got), scenario.contextual)
		}
	}
}

func TestStrayConsoleTestServerAndTerminalOutput(t *testing.T) {
	const server = "test-server/setup.ts"
	const main = "src/server.ts"
	const testEnv = "process.env.NODE_ENV = 'test'; "
	const coverage = "import {Provider} from '@vitest/coverage-v8/dist/provider.js'; "
	const message = "console.log('ready');"
	const errorReport = "provider.finish = () => console.error(err);"
	const newline = "if (options.progress && tty) process.stdout.write('\\n'); "
	const progress = "if (options.progress) { console.log(summary); }"
	for _, sample := range []struct {
		file, code string
		contextual bool
	}{
		{server, testEnv + message, true},
		{server, coverage + errorReport, true},
		{server, "import type {Provider} from '@vitest/coverage-v8'; " + message, false},
		{server, "const process = mock; " + testEnv + message, false},
		{server, "function test(){" + testEnv + "}" + message, false},
		{server, "process.env.NODE_ENV === 'test'; " + message, false},
		{main, testEnv + message, false},
		{main, coverage + message, false},
		{main, newline + progress, true},
		{main, "function finish(){if (flags.enabled && terminal) { process.stdout.write('\\n'); } if (flags.enabled) { console.log(summary); }}", true},
		{main, "const process = mock; " + newline + progress, false},
		{main, newline + "if (other.progress) console.log(summary);", false},
		{main, newline + "save(); " + progress, false},
		{main, newline + "if (options.other) console.log(summary);", false},
		{main, newline + "if (options.progress) return; else console.log(summary);", false},
		{main, newline + "if (options.progress) setTimeout(() => console.log(summary));", false},
		{main, "if (options.progress && tty) save(); " + progress, false},
		{main, progress, false},
		{main, "console.log('');", false},
		{main, "console.log('');" + message, true},
		{main, "console.log('', body);" + message, false},
	} {
		text := "import 'node:http'; import {logger} from './logger'; " + sample.code
		path := "/repo/" + sample.file
		files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), sample.file, ConsolePolicy{})
		if len(got) == 0 || (got[0].String("contextualReason") != "") != sample.contextual {
			t.Errorf("%s %s: want contextual=%v", sample.file, sample.code, sample.contextual)
		}
	}
}

func TestStrayConsoleSharedDebugAliasesAreLocal(t *testing.T) {
	const path = "/repo/src/worker.ts"
	const declaration = "var verbose = process.env.DEBUG === '1'; "
	const calls = "if (verbose) { console.log(a); console.log(b); } if (verbose) console.log(c);"
	const text = "import 'node:http'; function first() { " + declaration + calls +
		" } function second() { " + declaration + "verbose = enabled; " + calls + " }"
	files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
	got := CheckStrayConsole(files, parseTypeScript(text, path), "src/worker.ts", ConsolePolicy{})
	if len(got) != 6 {
		t.Fatalf("got %d findings, want six", len(got))
	}
	for i, finding := range got {
		if (finding.String("contextualReason") == debugConsoleReason) != (i < 3) {
			t.Errorf("only the unmodified alias should qualify, got unexpected result at call %d", i+1)
		}
	}
}

func TestStrayConsoleOperatorAndTestOutput(t *testing.T) {
	const cli = "import args from 'arg'; "
	const runner = "import {expect} from 'vitest'; "
	const container = "import {PostgreSqlContainer} from '@testcontainers/postgresql'; "
	const nodeTest = "import {it} from 'node:test'; "
	const call = "console.log('checking package');"
	const testCase = "it('checks metadata', async () => { " + call + " });"
	const migration = "console.log('Applying migrations');"
	const apply = "await db.migrate.latest();"
	for _, sample := range []struct {
		file, code string
		report     bool
	}{
		{"tooling/build.ts", cli + "function build(){ " + call + " } build();", false},
		{"tooling/build.ts", cli + "export interface Options {} " + call, false},
		{"tooling/build.ts", cli + "const build = () => { console.log(`Building ${name}`); }; build();", false},
		{"tooling/build.ts", cli + "app.get('/', () => { " + call + " });", true},
		{"tooling/build.ts", cli + "console.error(err);", false},
		{"tooling/build.ts", "export function handle(){ " + call + " }", true},
		{"tooling/build.ts", cli + "export function handle(){ " + call + " }", true},
		{"src/tooling-service.ts", cli + call, false},
		{"src/utils/tests.ts", runner + "export function check(){ " + call + " }", false},
		{"src/utils/tests.ts", "import type {Test} from 'vitest'; " + call, true},
		{"src/utils/tests.ts", call, true},
		{"src/requests.ts", runner + call, true},
		{"playwright-e2e/setup.ts", container + "export const start = async () => { " + call + " }", false},
		{"browser-e2e/setup.ts", "import {GenericContainer} from 'testcontainers'; " + call, false},
		{"playwright-e2e/setup.ts", "import type {Container} from 'testcontainers'; " + call, false},
		{"playwright-e2e/setup.ts", container + "app.get('/', () => { " + call + " });", false},
		{"src/client-e2e-service/setup.ts", container + call, true},
		{"src/setup.ts", container + call, true},
		{"src/reader.integ.mts", nodeTest + testCase, false},
		{"src/reader.integ.mts", "import {test} from 'node:test'; test('works', () => { " + call + " });", false},
		{"src/reader.integ.mts", runner + "import {it} from './service'; " + testCase, true},
		{"src/reader.integ.mts", "import type {TestContext} from 'node:test'; " + call, true},
		{"src/reader.integ.mts", nodeTest + "function service(it) { " + testCase + " }", true},
		{"src/reader.integ.mts", nodeTest + "app.get('/', () => { " + call + " });", true},
		{"src/reader.ts", nodeTest + testCase, true},
		{"src/database.ts", "async function upgrade(){ " + migration + apply + " }", false},
		{"src/database.ts", "async function upgrade(){ " + call + apply + " }", true},
		{"src/database.ts", "async function upgrade(){ " + migration + "await db.latest(); }", true},
		{"src/database.ts", "async function upgrade(){ " + migration + "save(); " + apply + " }", true},
		{"src/database.ts", "async function upgrade(){ console.log('Migration payload', body); " + apply + " }", true},
	} {
		path := "/repo/" + sample.file
		text := "import 'node:http'; " + sample.code
		files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), sample.file, ConsolePolicy{})
		if len(got) != 1 || (got[0].String("contextualReason") == "") != sample.report {
			t.Errorf("%s %s: got %d findings, want one with default visibility %v", sample.file, sample.code, len(got), sample.report)
		}
	}
}

func TestStrayConsoleBehindExplicitDebugSwitch(t *testing.T) {
	const path = "/repo/src/route.ts"
	const flag = "process.env.DEBUG === 'true'"
	const declaration = "var verbose = " + flag + "; "
	const guardedCall = "if (verbose) console.log(message);"
	for _, sample := range []struct {
		body       string
		contextual bool
	}{
		{"if (" + flag + ") console.log(message);", true},
		{"if (process.env.DEBUG === '1') { console.debug(message); }", true},
		{declaration + "await read(); " + guardedCall, true},
		{"const verbose = " + flag + "; " + guardedCall, true},
		{"const debug = true; if (debug) console.log(message);", false},
		{"if (enabled && !skip(message)) console.log(message);", false},
		{"if (process.env.DEBUG === 'false') console.log(message);", false},
		{"if (process.env.DEBUG) console.log(message);", true},
		{"if (" + flag + ") register(() => console.log(message));", false},
		{"if (" + flag + " || enabled) console.log(message);", false},
		{"if (" + flag + ") run(); else console.log(message);", false},
		{"const process = local; " + declaration + guardedCall, true},
		{declaration + "verbose = true; " + guardedCall, false},
		{declaration + "({verbose} = settings); " + guardedCall, true},
		{declaration + "var verbose = enabled; " + guardedCall, true},
		{declaration + "set(() => { verbose = true }); " + guardedCall, false},
		{declaration + "function inner(verbose) { " + guardedCall + " }", true},
		{declaration + "if (verbose) run(); console.log(message);", false},
	} {
		text := "import 'node:http'; async function handle() { " + sample.body + " }"
		files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), "src/route.ts", ConsolePolicy{})
		if len(got) != 1 {
			t.Errorf("%s: got %d findings, want one", sample.body, len(got))
			continue
		}
		if reason := got[0].String("contextualReason"); (reason != "") != sample.contextual {
			t.Errorf("%s: got reason %q, want contextual=%v", sample.body, reason, sample.contextual)
		}
	}
}
