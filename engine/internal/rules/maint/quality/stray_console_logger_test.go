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

func TestStrayConsoleStaysDefaultWithoutAnyManifest(test *testing.T) {
	const path = "/repo/src/route.ts"
	const text = "import 'node:http';\nconsole.error('failed');"
	files := vfstest.FromMap(map[string]string{path: text}, true)
	got := CheckStrayConsole(files, parseTypeScript(text, path), "src/route.ts", ConsolePolicy{Options: &core.CompilerOptions{}})
	if len(got) != 1 || got[0].String("contextualReason") != "" {
		test.Fatalf("got %d findings", len(got))
	}
}
