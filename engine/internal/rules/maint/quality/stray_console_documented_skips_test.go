package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func countStrayConsole(file string, code string) int {
	path := "/repo/" + file
	text := code + "\nimport 'node:path';"
	files := vfstest.FromMap(map[string]string{path: text, "/repo/package.json": "{}", "/repo/apps/desktop/package.json": "{}"}, true)
	return len(CheckStrayConsole(files, parseTypeScript(text, path), file, ConsolePolicy{}))
}

func TestStrayConsoleSkipsTheHooksOfElectronBuilder(test *testing.T) {
	const builder = `{"devDependencies":{"electron-builder":"26"}}`
	for _, sample := range []struct {
		name, file, manifest, config, text string
		reported                           int
	}{
		{"compiled hook in the manifest", "beforePackHook.ts", `{"devDependencies":{"electron-builder":"26"},"build":{"beforePack":"./build/desktop/beforePackHook.js"}}`, "", "", 0},
		{"hook in YAML", "build/notarize.js", builder, "electron-builder.yml", "appId: com.example\nafterSign: build/notarize.js\n", 0},
		{"hook in a script", "build/sign.cjs", builder, "electron-builder.cjs", "module.exports = { afterAllArtifactBuild: require('./build/sign.cjs') };", 0},
		{"another module beside it", "server.ts", `{"devDependencies":{"electron-builder":"26"},"build":{"beforePack":"./build/desktop/beforePackHook.js"}}`, "", "", 1},
		{"same name in another folder", "src/notarize.js", builder, "electron-builder.yml", "afterSign: build/notarize.js\n", 1},
		{"named for something else", "build/notarize.js", builder, "electron-builder.yml", "files:\n  - build/notarize.js\n", 1},
		{"hook name without a configuration", "src/afterSign.ts", builder, "", "", 1},
		{"package without electron-builder", "build/notarize.js", "{}", "electron-builder.yml", "afterSign: build/notarize.js\n", 1},
	} {
		path := "/repo/apps/desktop/" + sample.file
		text := "import 'node:path';\nconsole.log(job);"
		files := map[string]string{path: text, "/repo/package.json": "{}", "/repo/apps/desktop/package.json": sample.manifest}
		if sample.config != "" {
			files["/repo/apps/desktop/"+sample.config] = sample.text
		}
		findings := CheckStrayConsole(vfstest.FromMap(files, true), parseTypeScript(text, path), "apps/desktop/"+sample.file, ConsolePolicy{})
		if len(findings) != sample.reported {
			test.Errorf("%s: %d findings, want %d", sample.name, len(findings), sample.reported)
		}
	}
}

func TestStrayConsoleSkipsWhatItsPagePromises(test *testing.T) {
	const file = "src/worker.ts"
	const call = "console.log(job);"
	const electronImport = "import {app} from 'electron'; "
	const packagedElse = "if (app.isPackaged) { start(); } else { queue.on('fail', () => { " + call + " }); }"
	const levels = "info(text) { console.info(`[app] ${text}`); } warning(text) { console.warn(text); } "
	const errorLevel = "error(text, ...rest) { save(text); console.error(text, ...rest); } "
	for _, sample := range []struct {
		name, file, code string
		reported         int
	}{
		{"oxlint directive for the file", file, "/* oxlint-disable no-console */\n" + call, 0},
		{"oxlint directive with a reason", file, "/* oxlint-disable no-console -- prints for the operator */\n" + call, 0},
		{"oxlint line with a reason", file, "// oxlint-disable-next-line no-console - startup\n" + call, 0},
		{"oxlint line in a string", file, "const example = '// oxlint-disable-next-line no-console';\n" + call, 1},
		{"oxlint line before a statement", file, "// oxlint-disable-next-line no-console\nif (ready) " + call + "\n" + call, 1},
		{"oxlint directive for another rule", file, "/* oxlint-disable no-var */\n" + call, 1},
		{"after oxlint-enable", file, "/* oxlint-disable no-console */\n" + call + "\n/* oxlint-enable no-console */\n" + call, 1},
		{"oxlint directive in a string", file, "const help = '/* oxlint-disable no-console */';\n" + call, 1},

		{"unpackaged Electron branch", file, electronImport + packagedElse, 0},
		{"negated packaged check", file, electronImport + "if (!app.isPackaged) " + call, 0},
		{"required Electron", file, "const {app, shell} = require('electron'); " + packagedElse, 0},
		{"packaged Electron branch", file, electronImport + "if (app.isPackaged) { " + call + " }", 1},
		{"printing the packaged state", file, electronImport + "console.log('isPackaged:', app.isPackaged);", 1},
		{"app of another module", file, "import {app} from './server'; " + packagedElse, 1},
		{"app required from another module", file, "const {app} = require('./server'); " + packagedElse, 1},
		{"type import of Electron", file, "import type {app} from 'electron'; " + packagedElse, 1},
		{"shadowed Electron app", file, electronImport + "function run(app) { " + packagedElse + " }", 1},
		{"packaged check joined with another condition", file, electronImport + "if (app.isPackaged && ready) { start(); } else { " + call + " }", 1},
		{"packaged flag of another object", file, electronImport + "if (release.isPackaged) { start(); } else { " + call + " }", 1},

		{"electron-builder configuration", "apps/desktop/electron-builder.ts", call, 0},
		{"electron-builder CommonJS configuration", "electron-builder.cjs", call, 0},
		{"module named electron-builder away from the manifest", "src/services/electron-builder.ts", call, 1},
		{"other builder", "src/builder.ts", call, 1},
		{"file named after electron-builder", "src/electron-builder-status.ts", call, 1},
		{"folder named electron-builder", "src/electron-builder/status.ts", call, 1},
		{"example applications", "example-apps/credential-sync/lib/sync.ts", call, 0},
		{"folder named after an example", "src/example-reports/sync.ts", call, 1},
		{"runtime config module", "src/config.ts", call, 1},

		{"logger class under another name", file, "class LogHelper { static " + levels + errorLevel + "}", 0},
		{"logger object under another name", file, "const output = { " + "debug: (text) => console.log(text), trace: function (text) { console.log(text); }, success(text) { console.log(text); } };", 0},
		{"other method of a logger class", file, "class LogHelper { " + levels + errorLevel + "flush(job) { " + call + " } }", 1},
		{"call beside a logger class", file, "class LogHelper { " + levels + errorLevel + "} " + call, 1},
		{"service with an error method", file, "class Payments { error(text) { console.error(text); } }", 1},
		{"two levels under three names", file, "class Payments { " + levels + "warn(text) { console.warn(text); } }", 3},
		{"class with its own sentences", file, "class Payments { info() { console.log('Payment saved'); } warn(id) { console.warn(`Payment late ${id}`); } error(id) { console.error('Payment failed', id); } }", 3},
		{"logger that styles and tags the message", file, "class Output { info(text) { console.log(format('INFO', text)); } warn(text) { console.warn(style.yellow(text)); } error(text) { console.error('[error] ' + text); } }", 0},
		{"level method with its own sentence", file, "class LogHelper { " + levels + "debug(text) { console.log(text); } error() { console.error('Payment failed'); } }", 1},
		{"joined sentences", file, "class Payments { info(id) { console.log('Payment saved ' + id); } warn(id) { console.warn('Payment late ' + id); } error(id) { console.error('Payment failed ' + id); } }", 3},
		{"styled sentences", file, "class Payments { info(id) { console.log(style.blue('Payment saved'), id); } warn(id) { console.warn(style.red('Payment late'), id); } error(id) { console.error(style.red('Payment failed'), id); } }", 3},
		{"property named like the parameter", file, "class Jobs { info(id) { console.log(this.job.id); } warn(id) { console.warn(this.job.id); } error(id) { console.error(this.job.id); } }", 3},
		{"inner binding named like the parameter", file, "class Jobs { info(id) { run().then((id) => console.log(id)); } warn(id) { run().then((id) => console.warn(id)); } error(id) { run().then((id) => console.error(id)); } }", 3},
		{"response helper that also prints", file, "const reply = { success(res, body) { console.log(body); res.json(body); }, warning(res, body) { console.warn(body); res.json(body); }, error(res, body) { console.error(body); res.json(body); } };", 3},
	} {
		test.Run(sample.name, func(test *testing.T) {
			if got := countStrayConsole(sample.file, sample.code); got != sample.reported {
				test.Errorf("got %d findings, want %d", got, sample.reported)
			}
		})
	}
}
