package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestLibraryCallbackSignatures(t *testing.T) {
	const parameters = "(a, b, c, d, e, f)"
	const renderer = "(instance, td, row, col, prop, value, cellProperties)"
	const antlr = "const antlr4 = require('antlr4');\nclass Listener extends antlr4.error.ErrorListener { "
	files := vfstest.FromMap(map[string]string{"/app/package.json": "{}"}, true)
	for _, test := range []struct {
		name, code string
		contextual bool
	}{
		{"renderer", "function negative" + renderer + " { td.className = value; }\nHandsontable.renderers.registerRenderer('negative', negative);", true},
		{"renderer without the library", "function negative" + renderer + " { td.className = value; }", false},
		{"other list in a Handsontable file", "function negative(instance, td, row, col, value, prop, cellProperties) { Handsontable.draw(td); }", false},
		{"error listener", antlr + "syntaxError" + parameters + " { fail(a); } }", true},
		{"other method of a listener", antlr + "report" + parameters + " { fail(a); } }", false},
		{"error listener of another library", "class Listener extends Base.ErrorListener { syntaxError" + parameters + " { fail(a); } }", false},
		{"replace callback by name", "var pattern = /a/g;\nfunction link" + parameters + " { return a.replace(pattern, link); }\ntext = text.replace(pattern, link);", true},
		{"replace callback also called", "function link" + parameters + " { return a; }\ntext.replace(/a/g, link);\nlink(1, 2, 3, 4, 5, 6);", false},
		{"exported replace callback", "export function link" + parameters + " { return a; }\ntext.replace(/a/g, link);", false},
		{"exported constant replace callback", "export const link = " + parameters + " => a;\ntext.replace(/a/g, link);", false},
		{"replace method of the project", "function link" + parameters + " { return a; }\ntree.replace('root', link);", false},
		{"replace callback with a built expression", "const pattern = new RegExp(words);\nfunction link" + parameters + " { return a; }\ntext.replace(pattern, link);", true},
		{"other function with the name of a listener", "function open() { const failed = " + parameters + " => { save(a); };\nfailed(1, 2, 3, 4, 5, 6); }\nfunction watch() { const failed = () => {};\ncontents.on('did-fail-load', failed); }", false},
		{"named framework listener", "const failed = " + parameters + " => { save(a); };\ncontents.addListener('did-fail-load', failed);", true},
		{"named listener of the project", "const failed = " + parameters + " => { save(a); };\nbus.addListener('order-failed', failed);", false},
		{"keyboard-interactive listener", "client.on('keyboard-interactive', function redo" + parameters + " { redo(a); });", true},
	} {
		findings := CheckSizeLimits(files, parseTypeScript(test.code, "/app/sheet.ts"), "sheet.ts", nil, nil)
		if len(findings) != 1 || findings[0].RuleID() != "long-parameter-list" {
			t.Errorf("%s: expected one long parameter report, got %v", test.name, findings)
			continue
		}
		if reason := findings[0].String("contextualReason"); (reason != "") != test.contextual {
			t.Errorf("%s: reason = %q, want contextual = %v", test.name, reason, test.contextual)
		}
	}
}
