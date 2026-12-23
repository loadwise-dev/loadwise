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
		{"src/web.ts", "app.get('/', () => console.log(request));", false},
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
