package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestStrayConsoleIsContextualOnlyForProblemReportsWithoutALogger(test *testing.T) {
	const path = "/repo/apps/api/src/route.ts"
	bare := map[string]string{"/repo/package.json": `{"workspaces":["apps/*","packages/*"]}`, "/repo/apps/api/package.json": `{"dependencies":{"next":"16"}}`}
	for _, sample := range []struct {
		name, call string
		files      map[string]string
		contextual bool
	}{
		{"error report", "console.error('failed', error)", nil, true},
		{"warning", "console.warn('database not loaded')", nil, true},
		{"data dump", "console.log(body)", nil, false},
		{"debug dump", "console.debug(body)", nil, false},
		{"silent debug package", "console.error(error)", map[string]string{"/repo/apps/api/package.json": `{"dependencies":{"debug":"4"}}`}, true},
		{"package library", "console.error(error)", map[string]string{"/repo/apps/api/package.json": `{"dependencies":{"pino":"9"}}`}, false},
		{"framework logger", "console.error(error)", map[string]string{"/repo/apps/api/package.json": `{"dependencies":{"@medusajs/utils":"2"}}`}, false},
		{"root library", "console.error(error)", map[string]string{"/repo/package.json": `{"workspaces":["apps/*"],"devDependencies":{"winston":"3"}}`}, false},
		{"repository root library", "console.error(error)", map[string]string{"/repo/.git/HEAD": "", "/repo/package.json": `{"devDependencies":{"winston":"3"}}`}, false},
		{"library of an unrelated folder above", "console.error(error)", map[string]string{"/package.json": `{"dependencies":{"winston":"3"}}`}, true},
		{"dependencies of an unrelated folder above", "console.error(error)", map[string]string{
			"/repo/package.json": "{}", "/repo/apps/api/package.json": "{}", "/package.json": `{"dependencies":{"mongoose":"9"}}`}, false},
		{"sibling library", "console.error(error)", map[string]string{"/repo/packages/cli/package.json": `{"dependencies":{"winston":"3"}}`}, false},
		{"logger workspace", "console.error(error)", map[string]string{"/repo/packages/out/package.json": `{"name":"@acme/logger"}`}, false},
		{"exported workspace logger", "console.error(error)", map[string]string{"/repo/packages/core/package.json": `{"name":"@acme/core","exports":{"./logger":"./src/logger.ts"}}`}, false},
		{"sibling's private logger", "console.error(error)", map[string]string{"/repo/packages/mcp/package.json": `{"name":"@acme/mcp"}`, "/repo/packages/mcp/src/lib/logger.ts": ""}, true},
		{"remix logger module", "console.error(error)", map[string]string{"/repo/apps/api/app/services/logger.server.ts": ""}, false},
		{"no dependencies listed", "console.error(error)", map[string]string{"/repo/apps/api/package.json": "{}"}, false},
		{"imported wrapper", "import { report } from '../helpers/logger'; console.error(error)", nil, false},
		{"logger in scope", "const logger = makeLogger(); console.error(error)", nil, false},
		{"logger in another folder", "console.error(error)", map[string]string{"/repo/apps/api/src/config/logger.ts": "export const logger = build();"}, false},
		{"logger folder", "console.error(error)", map[string]string{"/repo/apps/api/src/config/logger/index.ts": "export default logger;"}, false},
		{"request logging middleware", "console.error(error)", map[string]string{"/repo/apps/api/src/middleware/logger.ts": "export const requestLogger = (req, res, next) => next();"}, true},
		{"middleware called logger", "console.error(error)", map[string]string{"/repo/apps/api/src/middleware/logger.ts": "export const logger = async (req, res, next) => next();"}, true},
		{"logger of the tests", "console.error(error)", map[string]string{"/repo/apps/api/test/helpers/logger.ts": "export const logger = fake();"}, true},
		{"logger of the scripts", "console.error(error)", map[string]string{"/repo/apps/api/scripts/shared/logger.ts": "export const logger = build();"}, true},
		{"logger elsewhere in the repository", "console.error(error)", map[string]string{"/repo/infra/deploy/logger.ts": "export const logger = build();"}, true},
		{"types of a logger", "console.error(error)", map[string]string{"/repo/apps/api/src/types/logger.ts": "export interface Logger {}"}, true},
		{"logger of a nested package", "console.error(error)", map[string]string{"/repo/apps/api/tools/x/package.json": "{}", "/repo/apps/api/tools/x/config/logger.ts": "export const logger = build();"}, true},
		{"local module", "console.error(error)", map[string]string{"/repo/apps/api/src/lib/logger.ts": ""}, false},
	} {
		text := "import 'node:http';\n" + sample.call + ";"
		project := map[string]string{path: text}
		for _, source := range []map[string]string{bare, sample.files} {
			for name, content := range source {
				project[name] = content
			}
		}
		files := vfstest.FromMap(project, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), "apps/api/src/route.ts", ConsolePolicy{Options: &core.CompilerOptions{}})
		if len(got) != 1 {
			test.Errorf("%s: got %d findings, want 1", sample.name, len(got))
			continue
		}
		if contextual := got[0].String("contextualReason") != ""; contextual != sample.contextual {
			test.Errorf("%s: contextual = %v, want %v", sample.name, contextual, sample.contextual)
		}
	}
}

func TestStrayConsoleLoggerVisibilityAtEachCall(test *testing.T) {
	const path = "/repo/src/route.ts"
	const text = "import 'node:http'; console.warn(first); const log = makeLogger(); log.warn(job); console.warn(second); console.error(last);"
	files := vfstest.FromMap(map[string]string{path: text, "/repo/package.json": `{"dependencies":{"next":"16"}}`}, true)
	got := CheckStrayConsole(files, parseTypeScript(text, path), "src/route.ts", ConsolePolicy{Options: &core.CompilerOptions{}})
	if len(got) != 3 {
		test.Fatalf("got %d findings, want 3", len(got))
	}
	for index, expected := range []bool{true, false, true} {
		if contextual := got[index].String("contextualReason") != ""; contextual != expected {
			test.Errorf("call %d contextual = %v, want %v", index, contextual, expected)
		}
	}
}

func TestStrayConsoleStaysDefaultWithoutAnyManifest(test *testing.T) {
	const path = "/repo/src/route.ts"
	const text = "import 'node:http';\nconsole.error('failed');"
	files := vfstest.FromMap(map[string]string{path: text}, true)
	got := CheckStrayConsole(files, parseTypeScript(text, path), "src/route.ts", ConsolePolicy{Options: &core.CompilerOptions{}})
	if len(got) != 1 || got[0].String("contextualReason") != "" {
		test.Fatalf("got %d findings", len(got))
	}
}
