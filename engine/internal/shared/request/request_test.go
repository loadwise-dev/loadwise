package request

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

func TestIsProvenFastifyReceiver(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"import fastify from 'fastify'; const app = fastify(); app.get('/', h);", true},
		{"import { fastify } from 'fastify'; const app = fastify(); app.get('/', h);", true},
		{"import type fastify from 'fastify'; const app = fastify(); app.get('/', h);", false},
		{"const fastify = require('fastify'); const app = fastify(); app.get('/', h);", true},
		{"const app = require('fastify')(); app.get('/', h);", true},
		{"import fastify from 'fastify'; const app = fastify().withTypeProvider(); app.get('/', h);", true},
		{"import fastify from 'fastify'; const app = fastify().withTypeProvider(x); app.get('/', h);", false},
		{"import fastify from 'fastify'; let app = fastify(); app.get('/', h);", false},
		{"import fastify from 'express'; const app = fastify(); app.get('/', h);", false},
		{"import fastify from 'fastify'; function f(app) { app.get('/', h); } const app = fastify();", false},
	} {
		file := parse("/server.ts", test.source)
		access := firstOfKind(file, ast.KindPropertyAccessExpression, func(node *ast.Node) bool { return node.Name().Text() == "get" })
		if access == nil {
			t.Fatalf("%s: no member call", test.source)
		}
		if got := IsProvenFastifyReceiver(access.Expression()); got != test.want {
			t.Errorf("%s: IsProvenFastifyReceiver = %t, want %t", test.source, got, test.want)
		}
	}
}

func TestFrameworkHandlerKind(t *testing.T) {
	for _, test := range []struct {
		fileName string
		source   string
		want     FrameworkHandlerKindValue
	}{
		{"/src/routes/api/+server.ts", "export async function GET(event) { return 1; }", FrameworkHandlerKindSveltekit},
		{"/src/routes/api/+server.ts", "export async function helper(event) { return 1; }", ""},
		{"/src/routes/+page.ts", "export function load() { return 1; }", ""},
		{"/src/routes/+page.server.ts", "export function load() { return 1; }", FrameworkHandlerKindSveltekit},
		{"/src/routes/+page.server.ts", "export const actions = { default: async (event) => { return 1; } };", FrameworkHandlerKindSveltekit},
		{"/src/routes/+page.server.ts", "export const actions = { default: async (event) => { return 1; }, ...other };", ""},
		{"/app/routes/users.tsx", "import { data } from 'react-router'; export async function loader() { return data(1); }", FrameworkHandlerKindRemix},
		{"/app/routes/users.tsx", "export async function loader() { return 1; }", ""},
		{"/lib/users.ts", "import { defineEventHandler } from 'h3'; defineEventHandler(async (event) => { return 1; });", FrameworkHandlerKindH3},
		{"/server/api/users.ts", "export default defineEventHandler(async (event) => { return 1; });", FrameworkHandlerKindH3},
		{"/lib/users.ts", "const handler = async (event) => 1; defineEventHandler(handler);", ""},
		{"/lib/app.ts", "import Koa from 'koa'; const app = new Koa(); app.use(async (ctx) => { ctx.body = 1; });", FrameworkHandlerKindKoa},
		{"/lib/app.ts", "import Koa from 'koa'; const app = new Koa(); app.use(async (ctx) => { return 1; });", ""},
		{"/lib/app.ts", "import Koa from 'koa'; const other = new Other(); other.use(async (ctx) => { ctx.body = 1; });", ""},
		{"/lib/app.ts", "import Router from '@koa/router'; const router = new Router(); router.get('/x', async (ctx) => { ctx.body = 1; });", FrameworkHandlerKindKoa},
		{"/lib/app.ts", "import Router from '@koa/router'; const router = new Router(); router.get(async (ctx) => { ctx.body = 1; });", ""},
		{"/app/controllers/users_controller.ts", "export default class UsersController { async index({ request }) { return 1; } }", FrameworkHandlerKindAdonis},
		{"/app/controllers/users_controller.ts", "export default class UsersController { private async index({ request }) { return 1; } }", ""},
	} {
		file := parse(test.fileName, test.source)
		var target *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if target != nil || !ast.IsFunctionLike(node) || node.Body() == nil {
				return
			}
			target = node
		})
		// The first function with a body is the handler under test in every case above.
		if target == nil {
			t.Fatalf("%s: no function", test.source)
		}
		if got := FrameworkHandlerKind(target); got != test.want {
			t.Errorf("%s: FrameworkHandlerKind = %q, want %q", test.source, got, test.want)
		}
	}
}

func TestImportBindingsOrderAndKinds(t *testing.T) {
	file := parse("/a.ts", "import a, { b as c, type d } from 'm'; import * as ns from 'n'; const { e, f: g } = require('r'); const h = require('s').t;")
	bindings := importBindings(file)
	wantOrder := []string{"a", "c", "d", "ns", "e", "g", "h"}
	got := bindings.Keys()
	if len(got) != len(wantOrder) {
		t.Fatalf("keys = %v, want %v", got, wantOrder)
	}
	for index, key := range wantOrder {
		if got[index] != key {
			t.Fatalf("keys = %v, want %v", got, wantOrder)
		}
	}
	for key, want := range map[string]FrameworkImport{
		"a":  {Module: "m", Imported: "default"},
		"c":  {Module: "m", Imported: "b"},
		"d":  {Module: "m", Imported: "d", TypeOnly: true},
		"ns": {Module: "n", Imported: "*"},
		"e":  {Module: "r", Imported: "e", IsTopLevelDeclaration: true},
		"g":  {Module: "r", Imported: "f", IsTopLevelDeclaration: true},
		"h":  {Module: "s", Imported: "t", IsTopLevelDeclaration: true},
	} {
		binding, _ := bindings.Get(key)
		if binding.Module != want.Module || binding.Imported != want.Imported || binding.TypeOnly != want.TypeOnly ||
			binding.IsTopLevelDeclaration != want.IsTopLevelDeclaration {
			t.Errorf("binding %s = %+v, want %+v", key, *binding, want)
		}
	}
}

func TestHasNamedExportModifier(t *testing.T) {
	for source, want := range map[string]bool{
		"export function f() {}":         true,
		"export default function f() {}": false,
		"function f() {}":                false,
		"export const f = () => 1;":      true,
	} {
		file := parse("/a.ts", source)
		declaration := firstOfKind(file, ast.KindFunctionDeclaration, func(*ast.Node) bool { return true })
		if declaration == nil {
			declaration = firstOfKind(file, ast.KindVariableDeclaration, func(*ast.Node) bool { return true })
		}
		if got := HasNamedExportModifier(declaration); got != want {
			t.Errorf("%s: HasNamedExportModifier = %t, want %t", source, got, want)
		}
	}
}

// A JSDoc cast of a JavaScript file is a parenthesized expression in the TypeScript tree, so koaReceiverPackage does not
// read the cast's type from it.
func TestKoaReceiverPackageIgnoresJSDocCast(t *testing.T) {
	source := "import Koa from 'koa';\n(/** @type {Koa} */ (other)).use(handler);\n"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app.js", Path: tspath.Path("/app.js")}, source, core.ScriptKindJS)
	access := firstOfKind(file, ast.KindPropertyAccessExpression, func(node *ast.Node) bool { return node.Name().Text() == "use" })
	if access == nil {
		t.Fatal("no member call")
	}
	if got := koaReceiverPackage(access.Expression()); got != "" {
		t.Errorf("koaReceiverPackage = %q, want empty", got)
	}
}
