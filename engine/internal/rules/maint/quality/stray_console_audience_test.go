package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestStrayConsoleForAParticularReader(t *testing.T) {
	const service = `{"dependencies":{"express":"4","pino":"9"}}`
	const serve = "import 'node:http'; "
	const transition = serve + "let paused = false; export function update(next: boolean) { if (paused === next) return; paused = next; "
	const progress = "console.log(next ? '[jobs] Pausing workers' : '[jobs] Resuming workers'); }"
	noLogger := map[string]string{"/repo/package.json": `{"dependencies":{"express":"4","chalk":"4"}}`}
	named := func(folder, name string) map[string]string {
		return map[string]string{"/repo/" + folder + "/package.json": `{"name":"` + name + `","dependencies":{"express":"4","pino":"9"}}`}
	}
	for _, sample := range []struct {
		name, file, code, reason string
		extra                    map[string]string
	}{
		{"status transition", "src/jobs.ts", transition + progress, "This tagged status message reports a state change only when the value changes.", nil},
		{"no change guard", "src/jobs.ts", serve + "export function update(next: boolean) { " + progress, "", nil},
		{"other condition", "src/jobs.ts", transition + "console.log(debug ? '[jobs] On' : '[jobs] Off'); }", "", nil},
		{"dynamic payload", "src/jobs.ts", transition + "console.log(next ? '[jobs] On' : payload); }", "", nil},
		{"coloured", "src/proxy.ts", serve + "import chalk from 'chalk'; export function go(url) { console.log(chalk.yellow(url)); }", colouredOutputReason, noLogger},
		{"coloured chain", "src/proxy.ts", serve + "const pc = require('picocolors'); export function go(url) { console.log(pc.bold.green(url)); }", colouredOutputReason, noLogger},
		{"coloured beside a logger", "src/proxy.ts", serve + "import chalk from 'chalk'; export function go(url) { console.log(chalk.yellow(url)); }", "", nil},
		{"shadowed colour name", "src/proxy.ts", serve + "import chalk from 'chalk'; export function go(chalk) { console.log(chalk.yellow('x')); }", "", noLogger},
		{"coloured error", "src/proxy.ts", serve + "import chalk from 'chalk'; export function go(url) { console.error(chalk.red(url)); }", "", nil},
		{"own colour helper", "src/proxy.ts", serve + "import { chalk } from './log-format'; export function go(url) { console.log(chalk.yellow(url)); }", "", nil},
		{"test support folder", "src/test-utilities/vm.ts", serve + "export function boot(vm) { console.log(vm.name); }", testSupportReason, nil},
		{"test support package", "packages/core/testing/src/request.ts", serve + "export function call(body) { console.log(body); }", testSupportReason,
			map[string]string{"/repo/packages/core/testing/package.json": `{"name":"@acme/core-testing","dependencies":{"express":"4"}}`}},
		{"test support name", "packages/kit/src/request.ts", serve + "export function call(body) { console.log(body); }", testSupportReason, named("packages/kit", "@acme/test-utils")},
		{"split testing service", "packages/ab-testing/src/assign.ts", serve + "export function call(body) { console.log(body); }", "", named("packages/ab-testing", "@acme/ab-testing")},
		{"laboratory service", "services/testing/src/order.ts", serve + "export function call(body) { console.log(body); }", "", named("services/testing", "@clinic/testing")},
		{"testing as a product", "src/testing/request.ts", serve + "export function call(body) { console.log(body); }", "", nil},
		{"development server", "build/vite/dev-server.js", serve + "function fail(error) { console.error('failed', error); } process.on('warning', fail);", developmentProgramReason, nil},
		{"development servers for users", "src/dev-server.ts", serve + "export class DevServer { start(id) { console.log('starting', id); } }", "", nil},
		{"development servers in CommonJS", "src/dev-server.js", serve + "module.exports = { start(id) { console.log('starting', id); } };", "", nil},
		{"seed in CommonJS", "src/db/seed.js", serve + "async function seed(row) { console.log('seeded', row); } module.exports = seed;", "", nil},
		{"seed with a private main", "db/parity/seed.ts", serve + "export const USER = 'a'; async function main(row) { console.log('seeded', row); } if (require.main === module) { main(1); }", developmentProgramReason, nil},
		{"seed that the application can call", "db/parity/seed.ts", serve + "export async function seed(row) { console.log('seeded', row); } if (require.main === module) { seed(1); }", "", nil},
		{"seed that only mentions require.main", "db/parity/seed.ts", serve + "// not guarded by require.main\nexport async function seed(row) { console.log('seeded', row); }", "", nil},
		{"seed program", "db/parity/seed.ts", serve + "async function seed(row) { console.log('seeded', row); } seed(1);", developmentProgramReason, nil},
		{"exported seed", "src/db/seed.ts", serve + "export function seed(row) { console.log('seeded', row); }", "", nil},
		{"seeding client", "src/torrent/seeder.ts", serve + "export function share(file) { console.log(file); }", "", nil},
	} {
		project := map[string]string{"/repo/package.json": service, "/repo/" + sample.file: sample.code}
		for path, text := range sample.extra {
			project[path] = text
		}
		if reason := strayConsoleReason(t, sample.name, project, sample.file); reason != sample.reason {
			t.Errorf("%s: reason = %q, want %q", sample.name, reason, sample.reason)
		}
	}
}

func TestStrayConsoleDebugLogHelper(t *testing.T) {
	for _, sample := range []struct {
		name, code string
		findings   int
	}{
		{"forwards its message", "function debugLog(message) { console.debug(`[executor] ${message}`); }", 0},
		{"adds its own words", "function debugLog(message) { console.debug(`starting ${message}`); }", 1},
		{"dumps one kind of value", "function debugLogUser(user) { console.debug(user); }", 1},
		{"named for something else", "function debugOrder(order) { console.debug(order); }", 1},
	} {
		const path = "/repo/src/executor.ts"
		if got := len(strayConsoleFindings(map[string]string{path: "import 'node:http';\n" + sample.code}, "src/executor.ts")); got != sample.findings {
			t.Errorf("%s: got %d findings, want %d", sample.name, got, sample.findings)
		}
	}
}

func strayConsoleFindings(project map[string]string, file string) []*rule.Finding {
	path := "/repo/" + file
	return CheckStrayConsole(vfstest.FromMap(project, true), parseTypeScript(project[path], path), file, ConsolePolicy{Options: &core.CompilerOptions{}})
}
