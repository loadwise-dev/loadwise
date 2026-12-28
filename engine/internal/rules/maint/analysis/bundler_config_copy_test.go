package analysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestBundlerConfigCopiesAreNotTheProjectsSource(t *testing.T) {
	// The attribute only steers language statistics: projects set it on folders they maintain, too.
	files := vfstest.FromMap(map[string]string{"/app/.gitattributes": "src/services/clients/** linguist-vendored\n"}, true)
	for _, sample := range []struct {
		file, rule string
		hidden     bool
	}{
		{"electron.vite.config.1686078226495.mjs", "var-declaration", true},
		{"apps/web/vite.config.1686078226495.mjs", "arguments-object", true},
		{"vite.config.js.timestamp-1760945763883.mjs", "var-declaration", true},
		{"apps/web/vitest.config.ts.timestamp-1700000000000-4f1a9c.mjs", "deprecated-node-api", true},
		{"electron.vite.config.1686078226495.mjs", "stray-console", false},
		{"electron.vite.config.mjs", "var-declaration", false},
		{"release.1686078226495.mjs", "var-declaration", false},
		{"tenants/shop.config.1686078226495.mjs", "var-declaration", false},
		{"vite.config.ts.timestamp-1700000000000-4f1a9c.mjs/setup.mjs", "var-declaration", false},
		{"src/services/clients/web/index.mjs", "var-declaration", false},
	} {
		findings := []*rule.Finding{rule.NewFinding(sample.file, 1, 1, sample.rule, "")}
		ContextualizeVendoredModule(files, parseSource("var local;"), "/app", sample.file, findings)
		if reason := findings[0].String("contextualReason"); (reason != "") != sample.hidden {
			t.Errorf("%s %s: reason = %q, want hidden = %v", sample.file, sample.rule, reason, sample.hidden)
		}
	}
}
