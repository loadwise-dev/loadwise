package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestStrayConsoleInTestHarnessAndRelays(t *testing.T) {
	const message = "console.log('ready');"
	const config = `export default {test: {globalSetup: ['./start-tests.ts', './prepare-data.ts'],
		// setupFiles: ['./old-setup.ts'],
		setupFiles: ["<rootDir>/mock-server", "./polyfills.ts", "./test-env.ts", "./inspect.ts", "./setup-legacy.js"], include: ["checks/**/*.live.ts"]}}`
	const runner = "import {describe} from 'vitest'; "
	const chunk = "child.stdout.on('data', (data) => { console.log(data.toString()); });"
	for _, sample := range []struct {
		file, code string
		contextual bool
	}{
		{"vitest.setup.ts", message, true},
		{"jest-global-setup.js", message, true},
		{"start-tests.ts", "export default () => { " + message + " };", true},
		{"prepare-data.ts", "export default () => { " + message + " };", false},
		{"old-setup.ts", message, false},
		{"mock-server.ts", message, true},
		{"polyfills.ts", message, false},
		{"inspect.ts", message, false},
		{"setup-legacy.js", "module.exports = {port: 1}; " + message, false},
		{"test-env.ts", "export const port = 1; " + message, false},
		{"src/start-tests.ts", message, false},
		{"src/setup.ts", message, false},
		{"checks/remote.live.ts", runner + "describe('remote', () => {}); " + message, true},
		{"checks/remote.live.ts", runner + "export const remote = () => describe; describe('remote', () => {}); " + message, false},
		{"checks/remote.live.ts", "const describe = (text) => text; describe('remote'); " + message, false},
		{"checks/remote.spec-like.ts", runner + "describe('remote', () => {}); " + message, false},
		{"checks/remote.live.ts", message, false},
		{"src/monitor.ts", chunk, true},
		{"src/monitor.ts", "child.stdout.on('data', data => { save(parse(text)); console.log(data.toString()); });", true},
		{"src/monitor.ts", "child.stdout.on('data', data => { save(parse(data)); console.log(data.toString()); });", false},
		{"src/monitor.ts", "monitor.on('stderr', (chunk) => { console.log('Error: ' + chunk); });", true},
		{"src/monitor.ts", "monitor.on('stdout', function (line) { console.log(`worker: ${line.toString().trim()}`); if (line.includes('done')) monitor.stop(); });", true},
		{"src/monitor.ts", "child.stderr?.on('data', (data) => console.error(String(data)));", true},
		{"src/monitor.ts", "child.stdout.on('data', (data) => { output += data.toString(); console.log(data.toString()); });", false},
		{"src/monitor.ts", "child.stdout.on('data', (data) => { const text = data.toString(); reply(text); console.log(String(data)); });", false},
		{"src/monitor.ts", "child.stdout.on('data', (data) => { console.log(data.toString()); events.emit('line', {text: data.toString()}); });", false},
		{"src/monitor.ts", "child.stdout.on('data', (data) => { console.log(data.includes('ready')); });", false},
		{"src/monitor.ts", "socket.on('data', (data) => { console.log(data.toString()); });", false},
		{"src/monitor.ts", "child.stdout.on('data', (data) => { console.log('got output'); });", false},
		{"src/monitor.ts", "child.stdout.on('data', (data) => { console.log(this.name, data.toString()); });", false},
		{"src/monitor.ts", "child.stdout.on('data', (data) => { console.log(parse(data)); });", false},
		{"src/monitor.ts", "child.stderr.on('data', (data) => { console.error(`failed ${data}`); log.error(data.toString()); });", false},
	} {
		path := "/repo/" + sample.file
		text := "import 'node:http'; import {logger} from './logger'; " + sample.code
		files := vfstest.FromMap(map[string]string{"/repo/package.json": `{}`, "/repo/vitest.config.ts": config, path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), sample.file, ConsolePolicy{})
		if len(got) != 1 || (got[0].String("contextualReason") != "") != sample.contextual {
			t.Errorf("%s %s: got %d findings %v, want one with contextual=%v", sample.file, sample.code, len(got), got, sample.contextual)
		}
	}
}
