package injectionrequestforgery

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestNamespaceRedirectClassificationRespectsFrameworkAndArgumentOrder(t *testing.T) {
	for _, test := range []struct{ module, expression, want string }{
		{"@sveltejs/kit", "framework.redirect(303, '/settings')", "'/settings'"},
		{"h3", "framework['sendRedirect'](event, '/settings')", "'/settings'"},
		{"unsupported-library", "framework.redirect(303, '/settings')", ""},
	} {
		project := testprogram.New(t, map[string]string{"case.ts": "import * as framework from '" + test.module + "'; " + test.expression + ";"})
		file := project.File(t, "case.ts")
		call := file.Statements.Nodes[1].AsExpressionStatement().Expression
		got := ""
		if target := FrameworkRedirectTarget(call, project.Checker); target != nil {
			got = testprogram.Text(file, target)
		}
		if got != test.want {
			t.Errorf("%s: target %q, want %q", test.expression, got, test.want)
		}
	}
}
