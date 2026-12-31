package queryloopsguard

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPasswordHashAtTerminal(t *testing.T) {
	const ask = "async function addAccount() { const answers = await ui.prompt(questions); hashSync(answers.secret) }"
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"import ui from 'inquirer';\n" + ask, true},
		{"const load = () => import('@inquirer/prompts');\n" + ask, true},
		{"import ui from './dialog';\n" + ask, false},
		{"import ui from 'inquirer';\nasync function addAccount() { hashSync(secret) }", false},
		{"import ui from 'inquirer';\nasync function addAccount(req) { await ui.prompt(req.body); hashSync(secret) }", false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/cli.ts", Path: "/cli.ts"}, example.source, core.ScriptKindTS)
		var call *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "hashSync" {
				call = node
			}
		}
		if got := asksAtTerminal(requestPathOwner(call), file); got != example.want {
			t.Errorf("%q: got %v", example.source, got)
		}
	}
}

func TestPasswordHashSaltFeedingAHash(t *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"function save(secret) { const seed = genSaltSync(12); return hashSync(secret, seed) }", true},
		{"function save(secret) { const seed = genSaltSync(12); return hash(secret, seed) }", false},
		{"function save(secret) { const seed = genSaltSync(12); return hashSync(secret, other) }", false},
		{"function save() { return genSaltSync(12) }", false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, example.source, core.ScriptKindTS)
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && node.Expression().Text() == "genSaltSync" && saltsReportedHash(node, (*ast.Node).Text) != example.want {
				t.Errorf("%q: want %v", example.source, example.want)
			}
		}
	}
}
