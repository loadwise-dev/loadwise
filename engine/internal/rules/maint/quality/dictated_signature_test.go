package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDictatedSignatures(t *testing.T) {
	const parameters = "(a, b, c, d, e, f)"
	files := vfstest.FromMap(map[string]string{"/app/package.json": "{}"}, true)
	for _, test := range []struct {
		name, code string
		contextual bool
	}{
		{"documented override", "class Sheet extends Base {\n/** @inheritDoc */\nonDelete" + parameters + " { this.render(); } }", true},
		{"override keyword", "class Sheet extends Base { override onDelete" + parameters + " { this.render(); } }", true},
		{"forwards to super", "class Sheet extends Base { onDelete" + parameters + " { super.onDelete(a, b, c, d, e, f); } }", true},
		{"other order", "class Sheet extends Base { onDelete" + parameters + " { super.onDelete(b, a, c, d, e, f); } }", false},
		{"other method", "class Sheet extends Base { onDelete" + parameters + " { super.render(a, b, c, d, e, f); } }", false},
		{"no base class", "class Sheet {\n/** @inheritDoc */\nonDelete" + parameters + " { this.render(); } }", false},
		{"new method", "class Sheet extends Base { onDelete" + parameters + " { this.render(); } }", false},
		{"constructor callback", "new Strategy(options, async " + parameters + " => { save(a); });", true},
		{"event listener", "app.on('certificate-error', " + parameters + " => { save(a); });", true},
		{"event of the project", "client.on('order-saved', " + parameters + " => { save(a); });", false},
		{"named action", "menu.register('save', " + parameters + " => { save(a); });", false},
		{"wrapped function", "const save = debounce(" + parameters + " => { store(a); });", false},
		{"dependency property", "function Panel" + parameters + " { return a; }\nPanel.deps = [A, B, C, D, E, F];", true},
		{"shorter dependency property", "function Panel" + parameters + " { return a; }\nPanel.deps = [A, B, C];", false},
		{"selector inputs", "const view = select(one, two, three, four, five, six, " + parameters + " => a);", true},
		{"method with a callback", "files.add(one, two, three, four, five, six, " + parameters + " => a);", false},
		{"fewer inputs", "const view = select(one, two, " + parameters + " => a);", false},
		{"module names", "define(['a', 'b', 'c', 'd', 'e', 'f'], function " + parameters + " { return a; });", true},
		{"plain list", "run([one, two, three, four, five, six], function " + parameters + " { return a; });", false},
		{"own function", "function save" + parameters + " { return a; }", false},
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
