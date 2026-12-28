package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDistributedComplexityRequiresProvenance(t *testing.T) {
	const manifest = `{"dependencies":{"widgets":"3.1.0","@types/widgets":"3.1.1"}}`
	const notes = "// patched to support console\n// patched to remove exports\n"
	const body = "function widget(left, right) { return left + right }"
	const compact = "lib.draw=function(a,b,c,d,e,f,g,h,i){a++;b++;c++;return a+b+c+d+e+f+g+h+i};"
	bundle := strings.Repeat(strings.Repeat(compact, 6)+"\n", 160)
	files := vfstest.FromMap(map[string]string{"/app/package.json": manifest}, true)
	for _, test := range []struct {
		file, code string
		line       int
		want       bool
	}{
		{"libs/widgets.js", notes + body, 3, true},
		{"libs/widgets.js", body, 1, false},
		{"libs/other.js", notes + body, 3, false},
		{"src/widgets.js", notes + body, 3, false},
		{"bundle.js", bundle, 5, true},
		{"bundle.js", bundle + body, 161, false},
		{"bundle.js", compact, 1, false},
		{"source.js", strings.Repeat(body+"\n", 1500), 3, false},
	} {
		original := rule.NewFinding(test.file, test.line, 1, "high-branch-complexity", "")
		findings := []*rule.Finding{original}
		ContextualizeVendoredModule(files, parseSource(test.code), "/app", test.file, findings)
		if (findings[0].String("contextualReason") != "") != test.want || original.String("contextualReason") != "" {
			t.Errorf("%s line %d: got %q, expected contextual %v", test.file, test.line, findings[0].String("contextualReason"), test.want)
		}
	}
}
