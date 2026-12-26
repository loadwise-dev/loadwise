package requestsources

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parse(fileName string, source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, source, core.ScriptKindTS)
}

func firstOfKind(file *ast.SourceFile, kind ast.Kind, accept func(node *ast.Node) bool) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if found == nil && node.Kind == kind && accept(node) {
			found = node
		}
	})
	return found
}

func TestIsHttpCall(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"fetch(url)", true},
		{"axios(url)", true},
		{"got(url)", true},
		{"other(url)", false},
		{"axios.get(url)", true},
		{"apiClient.post(url)", true},
		{"HTTP.put(url)", true},
		{"this.http.get(url)", true},
		{"this.client.delete(url)", false},
		{"axios.delete(url)", false},
		{"foo.get(url)", false},
	} {
		file := parse("/a.ts", test.source+";")
		call := firstOfKind(file, ast.KindCallExpression, func(*ast.Node) bool { return true })
		if got := IsHttpCall(call); got != test.want {
			t.Errorf("%s: IsHttpCall = %t, want %t", test.source, got, test.want)
		}
	}
}

func TestIsRequestPayloadWithoutChecker(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"req.body", true},
		{"request . query", true},
		{"req?.params", true},
		{"ctx.request.body", true},
		{"c.req.files", true},
		{"event.body", true},
		{"req.headers", false},
		{"other.body", false},
		{"this.req.body", false},
	} {
		file := parse("/a.ts", test.source+";")
		access := firstOfKind(file, ast.KindPropertyAccessExpression, func(node *ast.Node) bool {
			return node.Parent.Kind == ast.KindExpressionStatement
		})
		if got := IsRequestPayload(access, nil); got != test.want {
			t.Errorf("%s: IsRequestPayload = %t, want %t", test.source, got, test.want)
		}
	}
}

func TestIsRequestHandler(t *testing.T) {
	for _, test := range []struct {
		fileName string
		source   string
		want     bool
	}{
		{"/a.ts", "function h(req, res) { return 1; }", true},
		{"/a.ts", "function h(_request, h) { return 1; }", true},
		{"/a.ts", "function h(req) { return 1; }", false},
		{"/a.ts", "export function GET(req) { return 1; }", true},
		{"/a.ts", "export default function GET(req) { return 1; }", false},
		{"/app/users/route.ts", "export const POST = async () => { return 1; };", true},
		{"/app/users/route.ts", "export const helper = async () => { return 1; };", false},
		{"/pages/api/users.ts", "export default function (a) { return 1; }", true},
		{"/pages/api/users.ts", "export default function () { return 1; }", false},
		{"/a.ts", "'use server'; export async function save() { return 1; }", true},
		{"/a.ts", "export async function save() { 'use server'; return 1; }", true},
		{"/a.ts", "export async function save() { return 1; }", false},
		{"/a.ts", "const app = hono(); app.get('/x', (c) => c.json(1));", true},
		{"/a.ts", "app.get('x', (c) => c.json(1));", false},
		{"/a.ts", "app.use(async (c, next) => { c.req; });", true},
		{"/a.ts", "publicProcedure.input(schema).query(({ input }) => input);", true},
		{"/a.ts", "foo.query(({ input }) => input);", false},
		{"/a.ts", "class C { @Get() list() { return 1; } }", true},
		{"/a.ts", "class C { list() { return 1; } }", false},
		{"/a.ts", "import { Get as G } from '@nestjs/common'; class C { @G() list() { return 1; } }", true},
		{"/a.ts", "import * as N from '@nestjs/common'; class C { @N.Post() list() { return 1; } }", true},
		{"/a.ts", "function h(a: FastifyRequest, b) { return 1; }", true},
		{"/a.ts", "function h(a: FastifyRequest) { return 1; }", false},
		{"/a.ts", "import f from 'fastify'; const app = f(); app.get('/x', (request) => 1);", true},
	} {
		file := parse(test.fileName, test.source)
		function := firstOfKind(file, ast.KindFunctionDeclaration, func(*ast.Node) bool { return true })
		for _, kind := range []ast.Kind{ast.KindArrowFunction, ast.KindMethodDeclaration} {
			if function == nil {
				function = firstOfKind(file, kind, func(*ast.Node) bool { return true })
			}
		}
		if function == nil {
			t.Fatalf("%s: no function", test.source)
		}
		if got := IsRequestHandler(function); got != test.want {
			t.Errorf("%s: IsRequestHandler = %t, want %t", test.source, got, test.want)
		}
	}
}

func TestReachesResponse(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"function h(req, res) { const rows = []; return rows; }", true},
		{"function h(req, res) { const rows = []; res.json(rows); }", true},
		{"function h(req, res) { const rows = []; res.json({ rows }); }", true},
		{"function h(req, res) { const rows = []; return rows.length; }", false},
		{"function h(req, res) { const rows = []; return rows.map(x => x); }", true},
		{"function h(req, res) { const rows = []; return rows.find(x => x); }", false},
		{"function h(req, res) { const rows = []; const copy = rows; return copy; }", true},
		{"function h(req, res) { const rows = []; const { rows: items } = { rows }; return 1; }", false},
		{"function h(req, res) { const rows = []; log(rows); }", false},
		{"function h(req, res) { const rows = []; exportToExcel(res, rows); }", true},
		{"function h(req, res) { const rows = []; cb(() => rows); }", false},
	} {
		file := parse("/a.ts", test.source)
		handler := firstOfKind(file, ast.KindFunctionDeclaration, func(*ast.Node) bool { return true })
		value := firstOfKind(file, ast.KindArrayLiteralExpression, func(*ast.Node) bool { return true })
		if value == nil {
			value = firstOfKind(file, ast.KindObjectLiteralExpression, func(*ast.Node) bool { return true })
		}
		if got := ReachesResponse(value, handler); got != test.want {
			t.Errorf("%s: ReachesResponse = %t, want %t", test.source, got, test.want)
		}
		if enclosing := EnclosingRequestHandler(value); enclosing != handler {
			t.Errorf("%s: EnclosingRequestHandler did not find the handler", test.source)
		}
	}
}

func TestIsUserScopedQuery(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"find({ where: { userId: 1 } })", true},
		{"find({ where: { email } })", true},
		{"find({ where: { id: 1 } })", false},
		{"find({ where: ids })", false},
		{"find({ limit: 1 })", false},
		{"find()", false},
		{"find(({ where: { owner_id: 1 } }) as any)", true},
	} {
		file := parse("/a.ts", test.source+";")
		call := firstOfKind(file, ast.KindCallExpression, func(*ast.Node) bool { return true })
		if got := IsUserScopedQuery(call); got != test.want {
			t.Errorf("%s: IsUserScopedQuery = %t, want %t", test.source, got, test.want)
		}
	}
}

func TestHasRoutePathWithMissingFunction(t *testing.T) {
	file := parse("/a.ts", "app.get('/a', other, '/b');")
	call := firstOfKind(file, ast.KindCallExpression, func(*ast.Node) bool { return true })
	stranger := firstOfKind(file, ast.KindIdentifier, func(node *ast.Node) bool { return node.Text() == "app" })
	if !hasRoutePath(call, stranger) {
		t.Errorf("a function outside the arguments keeps all but the last argument, as slice(0, -1)")
	}
}
