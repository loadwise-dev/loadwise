package coreuncaught

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestJSONCastStaticSources(t *testing.T) {
	for _, test := range []struct {
		source string
		want   int
	}{
		{`function read(JSON: any, text: string) { return JSON.parse(text) as User }`, 0},
		{`function read(JSON: any, text: string) { return JSON["parse"](text) as User }`, 0},
		{`function read(text: string) { return JSON["parse"](text) as User }`, 1},
		{`function read(text: string) { return (JSON /* parser */ .parse)(text) as User }`, 1},
		{`function read(text: string) { return JSON.parse(JSON['stringify'](text)) as User }`, 0},
		{`function read(req: any) { return req["body"] as User }`, 1},
		{`async function read(res: any) { return await res['json']() as User }`, 1},
		{`async function read(res: any) { return await res.json( ) as User }`, 1},
		{`function read(text: string, parse: any) { return JSON[parse](text) as User }`, 0},
	} {
		project := testprogram.New(t, map[string]string{"src/read.ts": test.source})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "src/read.ts"), "rel")
		CheckJsonCasts(context)
		if got := len(context.Findings()); got != test.want {
			t.Errorf("%s: findings = %d, want %d", test.source, got, test.want)
		}
	}
}

func TestJSONSourceGuard(t *testing.T) {
	for _, text := range []string{
		"", "JSON.parse(value)", "notJSON.parse", "JSON.parser", "json.parse", "response.json()",
		"response.json( )", "req.body", "req.bodyText", "éJSON.parse", "\xff.body", ".json(\xff)",
	} {
		if got, want := hasJSONSource(text), jsonSourcePattern.Test(text); got != want {
			t.Errorf("hasJSONSource(%q) = %v, want %v", text, got, want)
		}
	}
}

func parseJSONSource(source string) *ast.SourceFile {
	const filename = "/src/json.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, source, core.ScriptKindTS)
}

func TestClaimsNothing(t *testing.T) {
	for _, test := range []struct {
		target string
		want   bool
	}{
		{"Promise<(Record<string, unknown> | undefined | null)>", true},
		{"Partial<User>", true}, {"{ id?: unknown }", true}, {"{ id?: any }", false}, {"{}", true},
		{"unknown[]", true}, {"any[]", true}, {"string[]", false}, {"Record<string, User>", false},
		{"Promise<null>", false}, {"undefined", false}, {"any | null", true}, {"Promise<User | null>", false},
		{"types.Partial<User>", false}, {"number | boolean | object | string", true},
	} {
		cast := parseJSONSource("raw as " + test.target).Statements.Nodes[0].Expression()
		if got := claimsNothing(cast.Type()); got != test.want {
			t.Errorf("claimsNothing(%s) = %v, want %v", test.target, got, test.want)
		}
	}
}

func TestJSONSources(t *testing.T) {
	for _, test := range []struct {
		source  string
		want    jsonSource
		request bool
	}{
		{"JSON.parse(JSON.stringify(input)) as User", "", false},
		{"JSON.parse(ctx.request.body) as User", parsedJSON, true},
		{"JSON.parse() as User", parsedJSON, false},
		{"JSON.parse(text) as User", parsedJSON, false},
		{"ctx.request.body as User", requestBody, true},
		{"await ctx.request.json() as User", requestBody, true},
		{"await response.json() as User", responseBody, false},
		{"response.json() as Promise<User>", responseBody, false},
		{"response.json() as User", "", false},
		{"await response.json(1) as User", "", false},
	} {
		cast := parseJSONSource(test.source).Statements.Nodes[0].Expression()
		source, request := jsonSourceOf(cast.Expression(), cast.Type(), nil)
		if source != test.want || request != test.request {
			t.Errorf("%s gave (%q,%v), want (%q,%v)", test.source, source, request, test.want, test.request)
		}
	}
}

func TestBuiltinModuleSpecifiers(t *testing.T) {
	for _, test := range []struct {
		name    string
		builtin bool
	}{
		{"path", true}, {"node:path/posix", true}, {"node:test/reporters", true}, {"test/reporters", false},
		{"node:node:path", false}, {"assert/strict", true}, {"node:sqlite", true}, {"sqlite", false}, {"./path", false}, {"path/", false},
	} {
		for _, source := range []string{"import parser from '" + test.name + "'", "const {posix} = require('" + test.name + "')"} {
			statement := parseJSONSource(source).Statements.Nodes[0]
			if ast.IsVariableStatement(statement) {
				statement = statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0].Name().Elements()[0]
			}
			if got := isBuiltinImport(statement); got != test.builtin {
				t.Errorf("isBuiltinImport(%s) = %v, want %v", source, got, test.builtin)
			}
		}
	}
}

func TestStringGuardOrder(t *testing.T) {
	for _, test := range []struct {
		source  string
		guarded bool
	}{
		{"if (typeof obj.id !== 'string') return; obj.id.trim()", true},
		{"obj.id.trim(); if (typeof obj.id !== 'string') return", false},
		{"if (typeof obj.id !== 'string') { log(); throw Error() } obj.id.trim()", true},
		{"if (typeof obj.id !== 'string') { log() } obj.id.trim()", false},
		{"if ('number' === typeof obj.id) obj.id.trim()", true},
		{"typeof obj.id === 'string' && obj.id.trim()", true},
		{"typeof obj.id !== 'string' || obj.id.trim()", true},
		{"typeof obj.name === 'string' && obj.id.trim()", false},
		{"Array.isArray(obj) ? obj.id.trim() : null", true},
		{"if (typeof obj.id === 'string') { function nested(){ obj.id.trim() } }", false},
	} {
		file := parseJSONSource("function run() { " + test.source + " }")
		var receiver *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "trim" {
				receiver = node.Expression().Expression().Expression()
			}
		}
		if receiver == nil {
			t.Fatalf("missing trim call in %s", test.source)
		}
		if got := callsStringMethodOnFieldOf(receiver); got == test.guarded {
			t.Errorf("%s gave unguarded=%v, want %v", test.source, got, !test.guarded)
		}
	}
}

func TestFieldWrites(t *testing.T) {
	references := func(source string) []*ast.Node {
		var identifiers []*ast.Node
		for _, node := range tsx.Preorder(parseJSONSource(source)) {
			if ast.IsIdentifier(node) && node.Text() == "obj" {
				identifiers = append(identifiers, node)
			}
		}
		return identifiers
	}
	reads := references("/* 😀 */ obj.id.trim(); obj.id = 1; obj.id.more = 2; obj[''] = 3; obj.name = 4")
	firstID := reads[1].Pos()
	emptyKey := reads[3].Pos()
	slices.Reverse(reads)
	writes := fieldWrites(reads)
	if len(writes) != 3 || writes["id"] != firstID || writes[""] != emptyKey {
		t.Fatalf("wrong field write positions %v, want id=%d and empty=%d", writes, firstID, emptyKey)
	}
	for _, source := range []string{"obj[key]=1", "obj={}", "obj.id=1; obj[other].value++"} {
		if writes := fieldWrites(references(source)); writes != nil {
			t.Errorf("expected unknown write for %s, got %v", source, writes)
		}
	}
}

func TestJSONNamesAndPropertyOrder(t *testing.T) {
	for _, name := range []string{"parseInt", "parseFloat", "isFinite", "JSON.parse", "schema.Parse", "isuser", "isÉquipe"} {
		call := parseJSONSource(name + "(raw)").Statements.Nodes[0].Expression()
		if name == "isFinite" {
			if !validatingFunctionName.Test(name) {
				t.Error("isFinite must reach the built-in predicate check")
			}
			continue
		}
		if IsValidatingCall(call, nil) {
			t.Errorf("%s unexpectedly validates", name)
		}
	}
	for _, name := range []string{"isUser", "parseURL", "ensureValid", "validateInput", "assertShape"} {
		if !validatingFunctionName.Test(name) {
			t.Errorf("expected validator name %s", name)
		}
	}
	literal := parseJSONSource("({ 'schema': first, schema: second, body, ['computed']: ignored })").Statements.Nodes[0].Expression().Expression()
	if propertyValue(literal, "schema").Text() != "first" || propertyValue(literal, "body").Text() != "body" || propertyValue(literal, "computed") != nil {
		t.Error("wrong static property selection")
	}
}
