package queryloopsguard

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestAnUnrelatedDeclarationAtTheSameOffsetsCannotProveALocalUrl(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"case.ts":     "function send() { sink(sharedUrl);                           }",
		"global.d.ts": "                          declare const sharedUrl: URL;",
	})
	url := testprogram.SinkArgument(t, project.File(t, "case.ts"), "sink")
	if !UrlReferenceEscapes(url.Parent, url, project.Checker) {
		t.Error("the URL of another file is taken for a local one")
	}
}

func TestOriginPrefixNeedsADirectMembershipResultAndAnUnchangedOrigin(t *testing.T) {
	source := ""
	for index, declaration := range []string{"function", "async function", "function*", "async function*"} {
		suffix := string(rune('0' + index))
		source += declaration + " member" + suffix + "(value: string) { return ['https://ready.example'].includes(value); }\n" +
			"function label" + suffix + "(origin: string) { if (member" + suffix + "(origin)) return `${origin}/status`; }\n"
	}
	project := testprogram.New(t, map[string]string{"case.ts": source})
	got := []bool{}
	tsx.ForEachDescendant(project.File(t, "case.ts").AsNode(), func(node *ast.Node) {
		if ast.IsTemplateExpression(node) {
			got = append(got, IsAllowedOriginPrefix(node, node, project.Checker))
		}
	})
	if want := []bool{true, false, false, false}; !slices.Equal(got, want) {
		t.Errorf("membership results = %v, want %v", got, want)
	}

	project = testprogram.New(t, map[string]string{"case.ts": `function prepare(origin: string) {
  const target = ` + "`${origin}/status`" + `;
  origin = 'https://ready.example';
  return () => {
    if (['https://ready.example'].includes(origin)) {
      return fetch(target);
    }
  };
}`})
	call := testprogram.Find(project.File(t, "case.ts"), func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "fetch"
	})
	if IsAllowedOriginPrefix(call, call.Arguments()[0], project.Checker) {
		t.Error("a reassigned origin is accepted")
	}
}
