package evidencefrontendseo

import (
	"testing"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/parser"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

func parseNavigationExpression(source string) *ast.Node {
	const name = "/site/page.tsx"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTSX)
	return file.Statements.Nodes[0].Expression()
}

func TestNavigationSkipsLinks(t *testing.T) {
	for _, tag := range []string{"a", "A", "Link", "NavLink"} {
		element := parseNavigationExpression("<" + tag + " onClick={() => location.assign('/pricing')} />")
		file := ast.GetSourceFileOfNode(element)
		CheckNavigationWithoutLink(element, rule.NewContext(nil, nil, file, "perf"))
	}
}

func TestTemplatePathPreservesSegmentsAfterInterpolations(t *testing.T) {
	expression := parseNavigationExpression("`/Σ/${slug}/settings/${id}?tab=1`")
	if path := templatePath(expression); path != "/Σ/\x00/settings/\x00?tab=1" {
		t.Fatalf("template path = %q", path)
	}
}

func TestNavigationAPIBoundaries(t *testing.T) {
	for _, source := range []string{"'/api'", "'/API/'", "'/Api?query'", "'/api#anchor'", "'//other.site'", "'relative'", "dynamic", "`/Api/${id}`"} {
		if target := internalPath(parseNavigationExpression(source), reactLink); target != nil {
			t.Errorf("unexpected navigation target for %q", source)
		}
	}
	for _, source := range []string{"'/apis'", "'/api-v1'", "'/docs/api'", "`/p/${slug}`", "'/\\u0061bout'"} {
		if target := internalPath(parseNavigationExpression("("+source+")"), reactLink); target == nil || target.source != source {
			t.Errorf("expected navigation target with source %q, got %#v", source, target)
		}
	}
}
