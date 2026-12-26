package injectionrequestforgery

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const remixDeclarations = "declare function redirect(target: string): Response;\n"

func isOwnPathInRoute(t *testing.T, route string, source string) bool {
	t.Helper()
	name := "app/routes/" + route
	project := testprogram.New(t, map[string]string{name: remixDeclarations + source})
	file := project.File(t, name)
	call := testprogram.Find(file, func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "redirect"
	})
	return isOwnRemixRoutePath(call, leadingOperand(call.Arguments()[0]), project.Checker)
}

func remixLoader(body string) string {
	return "export const loader = async ({ params, request }: any) => { const url = new URL(request.url); " + body + " };"
}

func TestARemixRouteWithAFixedFirstSegmentKeepsItsPathOnTheSite(t *testing.T) {
	const fixed = "_authenticated+/t.$teamUrl+/documents.$id._layout.tsx"
	renamed := remixLoader("throw redirect(url.pathname.replace(`/documents/${params.id}`, `/documents/${params.next}`));")
	for _, test := range []struct {
		name, route, source string
		want                bool
	}{
		{"flat folders", fixed, renamed, true},
		{"route folder", "account.email/route.tsx", renamed, true},
		{"function declaration", fixed, "export async function action({ request }: any) { const url = new URL(request.url); return redirect(url.pathname + '?done'); }", true},
		{"regular expression through a const", "orgs.$id.queues.ts", remixLoader("const base = url.pathname.replace(/\\/queues$/, '/limits'); return redirect(`${base}${url.search}`);"), true},
		{"splat route", "$.tsx", renamed, false},
		{"parameter first", "_app.$slug.tsx", renamed, false},
		{"index route", "_index.tsx", renamed, false},
		{"query value", fixed, remixLoader("return redirect(url.searchParams.get('next'));"), false},
		{"path assigned", fixed, remixLoader("url.pathname = params.next; return redirect(url.pathname);"), false},
		{"pattern without a slash", fixed, remixLoader("return redirect(url.pathname.replace('t', '/documents'));"), false},
		{"replacement from the request", fixed, remixLoader("return redirect(url.pathname.replace('/t', params.next));"), false},
		{"not a route handler", fixed, "function helper({ request }: any) { const url = new URL(request.url); return redirect(url.pathname); }", false},
		{"another request", fixed, "export const loader = async ({ body }: any) => { const url = new URL(body.url); return redirect(url.pathname); };", false},
	} {
		if got := isOwnPathInRoute(t, test.route, test.source); got != test.want {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
}
