package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestStrayConsoleRecognisesWhatTheFileIs(t *testing.T) {
	const message = "console.log('ready');"
	const scripts = `{"scripts":{"api:types":"echo","contract":"tsx tools-src/emit.ts","start":"node src/server.ts",` +
		`"stub:billing":"cross-env PORT=1 tsx watch src/billing.ts","build":"esbuild src/bundled.ts",` +
		`"seed":"node --require ./hooks.js src/shared.ts","serve":"node src/shared.ts"}}`
	for _, sample := range []struct {
		file, code string
		contextual bool
	}{
		{"apps/billing-mock-server/src/main.ts", message, true},
		{"packages/shop-e2e/src/cleanup.ts", message, true},
		{"packages/shop-e2e-tests/helpers/browser.ts", message, true},
		{"packages/shop-smoke-test/server/index.ts", "console.error(failure);", true},
		{"api/payment-api-stubs.ts", message, true},
		{"src/mockServer.ts", message, true},
		{"src/users.mock.ts", message, true},
		{"docs-kit/invoice-demo/src/db.ts", message, true},
		{"buildSrc/Installer.js", message, true},
		{"src/demography/report.ts", message, false},
		{"src/mockingbird.ts", message, false},
		{"src/mock-interview/session.ts", message, false},
		{"src/e2e-encryption/keys.ts", message, false},
		{"src/smoke-detector/alerts.ts", message, false},
		{"src/modules/demo/booking.ts", message, false},
		{"src/samples/laboratory.ts", message, false},
		{"src/report-generator.ts", message, false},
		{"tools-src/emit.ts", message, true},
		{"tools-src/emit.ts", "export const emit = () => 1; " + message, false},
		{"src/billing.ts", message, true},
		{"src/server.ts", message, false},
		{"src/bundled.ts", message, false},
		{"src/shared.ts", message, false},
		{"src/web.ts", "app.listen(port, () => { console.log(`up on ${port}`); });", true},
		{"src/web.ts", "server.on('listening', () => console.info('up'));", true},
		{"src/web.ts", "serve({fetch, port}, (info) => { console.log(info.port); });", true},
		{"src/web.ts", "app.listen(port, () => { console.error(failure); });", false},
		{"src/web.ts", "app.listen(port, () => { queue.on('job', () => console.log(job)); });", false},
		{"src/web.ts", "server.on('connection', () => console.log('client'));", false},
		{"src/web.ts", "console.log(`Billing API listening on ${host}:${port}`);", true},
		{"src/web.ts", "app.get('/plot', (req, res) => { console.log(`Serving plots on http://${req.headers.host}`); res.end(); });", false},
		{"src/web.ts", "console.log(`worker ready at`, baseUrl);", true},
		{"src/web.ts", "console.log(`started order ${orderId}`);", false},
		{"src/web.ts", "console.log(`fetching ${url}`);", false},
		{"src/web.ts", "const hooks = { async onListen(info) { console.log(info.name); } };", true},
		{"src/web.ts", "if (this.debug) console.log(job);", true},
		{"src/web.ts", "isDev && console.warn(job);", true},
		{"src/web.ts", "if (!options.silent) { console.info(job); }", true},
		{"src/web.ts", "function trace(job) { if (!verbose) return; console.log(job); }", true},
		{"src/web.ts", "if (options.silent) { console.log(job); }", false},
		{"src/web.ts", "if (device) console.log(job);", false},
		{"src/web.ts", "if (!isDev) console.log(job);", false},
		{"src/web.ts", "if (isDev || job.late) console.log(job);", false},
		{"src/web.ts", "function trace(job) { if (verbose) return; console.log(job); }", false},
		{"src/orders.fixture.ts", message, true},
		{"src/fixture-parser.ts", message, false},
		{"src/mock-server/requests.ts", message, false},
		{"harbor/mock-server/requests.ts", message, true},
		{"src/router/devtools/handler.ts", message, false},
		{"packages/devtools/handler.ts", message, true},
		{"src/web.ts", "console.log(`Invoice ready to download at ${file.url}`);", false},
		{"src/pack.ts", "import {execSync} from 'child_process'; execSync('tar'); console.log('packed');", true},
		{"src/pack.ts", "const id = /id=(.*)/.exec(line); console.log('packed');", false},
		{"src/pack.ts", "while (true) { writeFileSync('rows.json', rows()); console.log('wrote rows'); }", false},
		{"api/testdata/golden/rows.mjs", message, true},
		{"src/pack.ts", "writeFileSync('rows.json', rows()); console.log('wrote rows');", true},
		{"src/pack.ts", "import {confirm} from '@inquirer/prompts'; await confirm(); console.log('done');", true},
		{"src/pack.ts", "writeFileSync('rows.json', rows()); app.listen(80); console.log('wrote rows');", false},
		{"src/pack.ts", "export const pack = () => { writeFileSync('rows.json', rows()); console.log('wrote rows'); };", false},
		{"src/web.ts", "app.get('/', () => console.log(request));", false},
		// A message about an order is not a server's banner.
		{"src/web.ts", "function ship(order) { console.log(`order ${order.id} shipped on ${address}`); }", false},
		{"src/web.ts", "function ship(order) { console.log('order shipped on ' + address); }", false},
		{"src/web.ts", "function pay(order) { console.log('retrying the payment on ' + returnUrl); }", false},
		{"src/web.ts", "function pay(order) { console.log(`payment started, customer returns at ${callbackUrl}`); }", false},
		{"src/web.ts", "function pay(order) { console.log(`payment service started, customer returns at ${callbackUrl}`); }", false},
		{"src/web.ts", "function startOrder(order) { console.log(`Server running at ${url}`); }", false},
		{"src/web.ts", "const startServer = async () => { console.log(`Server running at ${url}`); };", true},
		{"src/web.ts", "async function up() { await app.listen(port); console.log(`Application is running on ${url}`); }", true},
		{"src/web.ts", "function onListening() { console.log('Listening on ' + port); }", true},
		{"src/web.ts", "(async () => { console.log(`Server running at ${url}`); })();", true},
		{"src/web.ts", "server.listen().then(({ url }) => { console.log(`Server ready at ${url}`); });", true},
		{"src/web.ts", "orders.each((url) => { console.log(`Server ready at ${url}`); });", false},
		{"src/web.ts", "console.log(`render coordinator on :${PORT}`);", true},
		{"src/web.ts", "function ship(order) { console.log(`order shipped on :${port}`); }", false},
		// A switch that the file has on, or that names what is off.
		{"src/web.ts", "const config = { debug: true }; if (config.debug) console.log(job);", false},
		{"src/web.ts", "const DEBUG = 1; if (DEBUG) console.log(job);", false},
		{"src/web.ts", "const debug = options.debug ?? true; if (debug) console.log(job);", false},
		{"src/web.ts", "function save(job, debug = true) { if (debug) console.log(job); }", false},
		{"src/web.ts", "function save(job, { verbose = true }) { if (verbose) console.log(job); }", false},
		{"src/web.ts", "class Jobs { debug = true; save(job) { if (this.debug) console.log(job); } }", false},
		{"src/web.ts", "const silent = false; if (!silent) console.log(job);", false},
		{"src/web.ts", "if (noDebug) console.log(job);", false},
		{"src/web.ts", "if (!disableDebug) console.log(job);", false},
		{"src/web.ts", "const config = { debug: false }; if (config.debug) console.log(job);", true},
		{"src/web.ts", "const DEBUG = 0; if (DEBUG) console.log(job);", true},
		{"src/web.ts", "connect({ debug: true }); if (options.debug) console.log(job);", true},
		{"src/web.ts", "if (args.v) options.verbose = true; if (options.verbose) console.log(job);", true},
		{"src/web.ts", "if (!(debug || verbose)) return; console.log(job);", false},
		// A file that brings up a server does not end.
		{"src/pack.ts", "import {startServer as boot} from './app'; execSync('migrate'); await boot(); console.log('up');", false},
		{"src/pack.ts", "import {main} from './server/index.js'; execSync('migrate'); main().catch(report); console.log('up');", false},
		{"src/pack.ts", "const {startServer: boot} = require('./app'); execSync('migrate'); boot(); console.log('up');", false},
		{"src/pack.ts", "import express from 'express'; execSync('migrate'); mount(express); console.log('up');", false},
		{"src/pack.ts", "execSync('migrate'); await bot.launch(); console.log('up');", false},
		{"src/pack.ts", "execSync('migrate'); const browser = await chromium.launch(); console.log('up');", true},
		{"src/pack.ts", "execSync('migrate'); report(await timer.start()); console.log('done');", true},
		{"src/pack.ts", "import {main} from './report'; execSync('migrate'); await main(); console.log('done');", true},
	} {
		path := "/repo/" + sample.file
		text := "import 'node:http'; import {logger} from './logger'; " + sample.code
		files := vfstest.FromMap(map[string]string{"/repo/package.json": scripts, path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), sample.file, ConsolePolicy{})
		if len(got) != 1 || (got[0].String("contextualReason") != "") != sample.contextual {
			t.Errorf("%s %s: got %d findings, want one with contextual=%v", sample.file, sample.code, len(got), sample.contextual)
		}
	}
}

func TestStrayConsoleSaysWhichSwitchHidesAMessage(t *testing.T) {
	const path = "/repo/src/web.ts"
	for condition, want := range map[string]string{"options.debug": diagnosticReason, "!options.silent": silenceReason, "!(quiet || late)": silenceReason} {
		text := "import 'node:http'; if (" + condition + ") console.log(job);"
		files := vfstest.FromMap(map[string]string{path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), "src/web.ts", ConsolePolicy{})
		if len(got) != 1 || got[0].String("contextualReason") != want {
			t.Errorf("%s: got %v, want %q", condition, got, want)
		}
	}
}
