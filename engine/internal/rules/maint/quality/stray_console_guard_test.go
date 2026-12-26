package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func checkConsoleContext(t *testing.T, text string, contextual bool) {
	t.Helper()
	const file = "src/app.ts"
	const path = "/repo/" + file
	text = "import 'node:http'; " + text
	files := vfstest.FromMap(map[string]string{path: text}, true)
	findings := CheckStrayConsole(files, parseTypeScript(text, path), file, ConsolePolicy{})
	if len(findings) != 1 || (findings[0].String("contextualReason") != "") != contextual {
		t.Errorf("%s: got %d findings, want one with contextual=%v", text, len(findings), contextual)
	}
}

func TestConsoleAfterProductionReturn(t *testing.T) {
	const guard = "if (process.env.NODE_ENV === 'production') "
	const output = "console.log(error);"
	for _, sample := range []struct {
		body       string
		contextual bool
	}{
		{guard + "{return res.json({status:403});} try {run()} catch(error){" + output + "}", true},
		{guard + "return; " + output, true},
		{guard + "{if (blocked) return;} " + output, false},
		{"if (process.env.NODE_ENV === 'production' && blocked) return; " + output, false},
		{"if (process.env.NODE_ENV === 'pro duction') return; " + output, false},
		{"if (process.env.NODE_ENV !== 'production') return; " + output, false},
		{"if (disabled) {" + guard + "return;} " + output, false},
		{output + guard + "return;", false},
		{guard + "return; function handler(){" + output + "}", false},
		{"try {" + guard + "return;} finally {" + output + "}", false},
		{guard + "return; var process; " + output, false},
	} {
		checkConsoleContext(t, "function handle() {"+sample.body+"}", sample.contextual)
	}
	checkConsoleContext(t, "function handle(process) {"+guard+"return; "+output+"}", false)
	checkConsoleContext(t, "import process = require('./config'); function handle(){"+guard+"return; "+output+"}", false)
	checkConsoleContext(t, "namespace process { export const env = {} } function handle(){"+guard+"return; "+output+"}", false)
	checkConsoleContext(t, "declare module 'console' {interface Options {}} "+output, false)
	checkConsoleContext(t, "namespace console {export type Theme = string;} "+output, false)
}
