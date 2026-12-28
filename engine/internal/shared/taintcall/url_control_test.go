package taintcall_test

import (
	"strings"
	"testing"

	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of the TypeScript taint tests that ask more than a trace: who controls a URL, untraced parameters, cycles,
// boxed strings and numeric helpers.

const urlSinkDeclaration = "declare function sink(value: unknown): void;"

var typedExpressStub = strings.Join([]string{
	"export interface Request { body: any; query: Record<string, string>; params: Record<string, string>;",
	"  headers: Record<string, string>; user?: { id: string }; get(name: string): string | undefined }",
	"export interface Response { send(body: unknown): Response; redirect(url: string): void }",
	"export interface Router { get(path: string, ...handlers: ((req: Request, res: Response) => unknown)[]): Router;",
	"  post(path: string, ...handlers: ((req: Request, res: Response) => unknown)[]): Router }",
	"export function Router(): Router;",
	"declare function express(): Router; export default express;",
}, "\n")

func urlRoute(body string, preamble string) string {
	return strings.Join([]string{
		"import express from 'express';", urlSinkDeclaration, preamble, "const app = express();",
		"app.get('/items', (req, res) => { " + body + " });",
	}, "\n")
}

// sinkArguments are the first arguments of the sink() calls of main.ts.
func sinkArguments(t *testing.T, source string) (*testprogram.Project, []*ast.Node) {
	t.Helper()
	project := testprogram.New(t, map[string]string{"main.ts": source, "node_modules/express/index.d.ts": typedExpressStub})
	arguments := []*ast.Node{}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "sink" {
			arguments = append(arguments, node.Arguments()[0])
		}
		node.ForEachChild(visit)
		return false
	}
	project.File(t, "main.ts").AsNode().ForEachChild(visit)
	if len(arguments) == 0 {
		t.Fatalf("no sink() call in %s", source)
	}
	return project, arguments
}

func TestUrlControlEqualsTypescriptTests(t *testing.T) {
	formatter := "const formatPath = (team: string) => { return `/teams/${team}/documents`; };"
	cases := []struct {
		body, preamble, part string
	}{
		{body: "sink('https://api.example.com/items/' + req.query.id);", part: "path"},
		{body: "sink(req.query.target);", part: "whole"},
		{body: "sink('https://api.example.com/items');"},
		{body: "const destination = `https://${req.query.host}/items`; sink(destination);", part: "host"},
		{body: "const target = new URL('/items', req.query.base); sink(target);", part: "whole"},
		{body: "const target = new URL(req.query.url); sink(target.pathname);", part: "path"},
		{body: "sink(req.query.pathname);", part: "whole"},
		{body: "sink(`/${req.query.target}`);", part: "whole"},
		{body: "const base = formatPath(req.params.team); sink(`${base}/edit`);", preamble: formatter, part: "path"},
		{body: "const base = formatPath(\"assigned-team\"); sink(`${base}/${req.params.id}`);", preamble: formatter, part: "path"},
		{body: "let target = ''; target = 'https://'; target += String(req.query.host); sink(target);", part: "whole"},
		{body: "const target = new URL('https://' + 'example.test/' + String(req.query.segment), String(req.query.base)); sink(target);", part: "path"},
		{body: "const target = new URL('items/' + String(req.query.segment), String(req.query.base)); sink(target);", part: "whole"},
	}
	for _, test := range cases {
		project, arguments := sinkArguments(t, urlRoute(test.body, test.preamble))
		part := ""
		if control := (*taintcall.CreateTaint(project.Program)).UrlControl(arguments[0]); control != nil {
			part = string(control.Part)
		}
		if part != test.part {
			t.Errorf("%s: part %q, want %q", test.body, part, test.part)
		}
	}
}

func TestUntracedParameterHasNoKnownSource(t *testing.T) {
	for source, want := range map[string]bool{
		urlSinkDeclaration + "\nexport function run(text: string) { sink(text); }": true,
		urlRoute("sink(req);", ""):              false,
		urlSinkDeclaration + "\nsink('fixed');": false,
	} {
		project, arguments := sinkArguments(t, source)
		if got := (*taintcall.CreateTaint(project.Program)).IsUntracedParameter(arguments[0]); got != want {
			t.Errorf("%s: %v, want %v", source, got, want)
		}
	}
}

// One analysis answers every sink of the program, so a miss cached inside a cycle must not hide a later sink.
func TestCyclesAndBoxedStringsKeepTheTrace(t *testing.T) {
	cycle := "let a = ''; let b = ''; a = b || req.query.x; b = a; "
	cases := []struct {
		body   string
		kind   model.SinkKind
		traced []bool
	}{
		{cycle + "sink(a); sink(b);", "sql", []bool{true, true}},
		{cycle + "sink(b); sink(a);", "sql", []bool{true, true}},
		{"sink(new String('prefix-').concat(req.body.name));", "nosql", []bool{false}},
		{"sink(new String('prefix-').concat(req.body.name));", "sql", []bool{true}},
	}
	for _, test := range cases {
		project, arguments := sinkArguments(t, urlRoute(test.body, ""))
		api := taintcall.CreateTaint(project.Program)
		for index, argument := range arguments {
			if got := (*api).Trace(argument, test.kind, nil) != nil; got != test.traced[index] {
				t.Errorf("%s %s sink %d: traced %v", test.body, test.kind, index, got)
			}
		}
	}
}

func TestShadowedNumericHelperIsNotASanitizer(t *testing.T) {
	declaration := urlSinkDeclaration + " declare const raw: string; "
	for source, want := range map[string]bool{
		"sink(parseInt(raw));":                                                     true,
		"sink(Number.parseFloat(raw));":                                            true,
		"const parseInt = (value: string) => value; sink(parseInt(raw));":          false,
		"const Math = { floor: (value: string) => value }; sink(Math.floor(raw));": false,
	} {
		project, arguments := sinkArguments(t, "export {};\n"+declaration+source)
		if got := taintpath.IsNumericCall(arguments[0], project.Checker); got != want {
			t.Errorf("%s: %v, want %v", source, got, want)
		}
	}
}
