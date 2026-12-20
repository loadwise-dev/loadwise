package coreuncaught

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestFileRoute(test *testing.T) {
	for _, example := range []struct {
		path     string
		pathless *jsre.Regexp
		expected string
	}{
		{"(group)/api/(team)/webHooks/😀/", groupSegment, "/api/webHooks/😀"},
		{"_layout/(group)/webhooks/_provider", groupSegment, "/_layout/webhooks/_provider"},
		{"_layout/(group)/webhooks/_provider", remixPathlessSegment, "/webhooks"},
		{"(webhook)/_layout", remixPathlessSegment, "/"},
		{"(a\u2028b)/hooks", groupSegment, "/(a\u2028b)/hooks"},
	} {
		if actual := fileRoute(example.path, example.pathless); actual != example.expected {
			test.Errorf("fileRoute(%q) = %q, want %q", example.path, actual, example.expected)
		}
	}
	if !webhookPath.Test("/WeBHooks") || privateNextSegment.Test("/team_name") || !privateNextSegment.Test("app/_private") {
		test.Error("unexpected webhook case or private segment match")
	}
}

func TestNestPathsPreservesArrayOrder(test *testing.T) {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/nest.ts", Path: "/nest.ts"},
		"['stripe', [`webhook`, ...paths], ('🚀' as const), 'stripe']", core.ScriptKindTS)
	actual := nestPaths(file.Statements.Nodes[0].Expression(), nil)
	expected := []string{"stripe", "webhook", "", "🚀", "stripe"}
	if !slices.Equal(actual, expected) {
		test.Errorf("nestPaths = %q, want %q", actual, expected)
	}
	if unknown := nestPaths(nil, nil); !slices.Equal(unknown, []string{""}) {
		test.Errorf("missing decorator argument returned %q", unknown)
	}
}

func TestExportSpecifiersPreservesExportOrder(test *testing.T) {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/route.ts", Path: "/route.ts"},
		"export type { POST } from './types'; export { type POST, f as action, get as GET }; export { stripe as POST } from './stripe';", core.ScriptKindTS)
	exports := exportSpecifiers(file, map[string]bool{"POST": true, "action": true})
	if len(exports) != 2 || exports[0].At.Text() != "action" || exports[1].At.Text() != "POST" {
		test.Fatalf("unexpected ordered exports: %+v", exports)
	}
	for _, exported := range exports {
		if exported.Handler.Name() != exported.At {
			test.Errorf("expected report location on exported name %q", exported.At.Text())
		}
	}
}
