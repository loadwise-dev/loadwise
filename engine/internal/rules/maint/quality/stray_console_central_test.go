package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestStrayConsoleAllowsMigrationsAndCentralErrorHandlers(test *testing.T) {
	for _, sample := range []struct {
		name, text string
		want       int
	}{
		{"src/preview.ts", "console.log();", 0},
		{"src/server.ts", "function logServer(event: string) { console.log(`[server] ${new Date().toISOString()} ${event}`) }", 0},
		{"src/server.ts", "function logStart(port: number) { console.log(`listening on ${port}`) }", 1},
		{"src/server.ts", "function logReady() { console.log(state) }", 1},
		{"src/server.ts", "function report(event: string) { console.log(event) }", 1},
		{"dev-env/mock-server.ts", "console.log('adding posts');", 0},
		{"src/dev-environment.ts", "console.log('served');", 1},
		{"src/preview.ts", "console.error();", 0},
		{"src/preview.ts", "console.trace();", 1},
		{"src/preview.ts", "console.log('');", 1},
		{"src/migrations.ts", "console.log('done');", 0},
		{"src/data-migration.ts", "console.log('done');", 0},
		{"src/migration-runs/service.ts", "console.warn('the rest run on the next boot');", 1},
		{"src/migration-guide.ts", "console.log('served');", 1},
		{"src/immigrate.ts", "console.log('served');", 1},
		{"src/route.ts", "export const h = new Handler({ interceptors: [onError((error) => { console.error(error) })] });", 0},
		{"src/app.ts", "app.onError((error, context) => { console.error(error); return context.text('no') });", 0},
		{"src/app.ts", "app.onError((error) => { console.log(error) });", 1},
		{"src/query.ts", "export const save = useMutation({ onError: (error) => console.error(error) });", 1},
		{"src/upload.ts", "upload(file, onError((error) => { console.error(error) }));", 1},
	} {
		text := "import 'node:http';\n" + sample.text
		path := "/repo/" + sample.name
		files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), sample.name, ConsolePolicy{Options: &core.CompilerOptions{}})
		if len(got) != sample.want {
			test.Errorf("%s %q: got %d findings, want %d", sample.name, sample.text, len(got), sample.want)
		}
	}
}
