package exposureprototype

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestKoaResponseBodyRequiresContextBinding(t *testing.T) {
	for _, test := range []struct {
		source   string
		response bool
	}{
		{"const ctx = {}; ctx.body = 1", false},
		{"function render(ctx) { ctx.body = 1 }", true},
		{"import { Context } from 'hono'; function render(ctx: Context) { ctx.body = 1 }", false},
		{"import Koa from 'koa'; const app = new Koa(); app.use(ctx => { ctx.body = 1 })", true},
		{"export function handler(ctx, next) { ctx.response.body = 1 }", true},
		{"export function handler(ctx, next) { ctx.body = 1 }", true},
		{"function render(title, ctx) { ctx.response.body = 1 }", true},
		{"class Home { show() { const { ctx } = this; ctx.body = 1 } }", true},
		{"class Home { show() { const ctx = this.ctx; ctx.body = 1 } }", true},
		{"async function render({ ctx }) { ctx.body = 1 }", true},
		{"import Koa from 'koa'; const app = new Koa(); app.use(context => { const ctx = context; ctx.body = 1 })", true},
		{"import { Context } from 'hono'; function render(context: Context) { const ctx = context; ctx.body = 1 }", false},
		{"const mail = { body: '' }; const ctx = mail; ctx.body = 1", false},
		{"export function handler(ctx, next) { ctx.record.body = 1 }", false},
		{"export function handler(ctx) { { const ctx = {}; ctx.body = 1 } }", false},
	} {
		options := ast.SourceFileParseOptions{FileName: "/app.ts", Path: "/app.ts"}
		file := parser.ParseSourceFile(options, test.source, core.ScriptKindTS)
		checker := scanservice.IsolatedChecker(&rule.Scan{}, file)()
		var target *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsBinaryExpression(node) {
				target = node.AsBinaryExpression().Left
			}
		})
		if target == nil || isKoaResponseBody(target, checker) != test.response {
			t.Errorf("%s: expected response = %v", test.source, test.response)
		}
	}
}
