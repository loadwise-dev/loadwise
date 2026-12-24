package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestStrayConsoleAsLoggerFallback(test *testing.T) {
	const path = "/repo/src/route.ts"
	for _, sample := range []struct {
		name, call string
		contextual bool
	}{
		{"logger fallback", "if (this.logger) { this.logger(m) } else { console.log(m) }", true},
		{"conditional fallback", "options.log ? options.log(m) : console.log(m)", true},
		{"named after its use", "if (requestLogger) requestLogger.info(m); else console.log(m)", true},
		{"private field", "if (this._log) this._log(m); else console.log(m)", true},
		{"blog", "blog ? blog(m) : console.log(m)", false},
		{"catalog", "catalog ? catalog.add(m) : console.log(m)", false},
		{"login", "if (login) login(m); else console.log(m)", false},
		{"other else branch", "if (ready) { start() } else { console.log(m) }", false},
	} {
		text := "import 'node:http';\n" + sample.call + ";"
		files := vfstest.FromMap(map[string]string{"/repo/package.json": `{"dependencies":{"pino":"9"}}`, path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), "src/route.ts", ConsolePolicy{Options: &core.CompilerOptions{}})
		if len(got) != 1 {
			test.Errorf("%s: got %d findings, want 1", sample.name, len(got))
			continue
		}
		if reason := got[0].String("contextualReason"); (reason != "") != sample.contextual {
			test.Errorf("%s: reason = %q, want contextual = %v", sample.name, reason, sample.contextual)
		}
	}
}
