package securitybindings

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parse(t *testing.T, text string) *ast.SourceFile {
	t.Helper()
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/project/file.ts", Path: "/project/file.ts"}, text, core.ScriptKindTS)
}

// identifiersNamed lists the identifier nodes with the text, in source order.
func identifiersNamed(file *ast.SourceFile, text string) []*ast.Node {
	var found []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == text {
			found = append(found, node)
		}
	})
	return found
}

func TestModuleName(t *testing.T) {
	cases := map[string]string{
		"fs":                   "fs",
		"node:fs":              "fs",
		"node:node:fs":         "node:fs",
		"@types/express":       "express",
		"@types/babel__core":   "@babel/core",
		"@types/babel__core/x": "@babel/core/x",
		"@types/a__":           "a__",
		"@types/a__/x":         "a__/x",
		"@types/_a":            "_a",
		"@types/a_b__c":        "a_b__c",
		"@types/a__b__c":       "@a/b__c",
		"@types/":              "@types/",
		"@types//x":            "@types//x",
		"node:@types/node":     "node",
		"@scope/package":       "@scope/package",
		"@types/__x":           "__x",
		"types/express":        "types/express",
		"node:":                "",
		"@types/aws-lambda/trigger/api-gateway-proxy": "aws-lambda/trigger/api-gateway-proxy",
	}
	for specifier, want := range cases {
		if got := ModuleName(specifier); got != want {
			t.Errorf("ModuleName(%q) = %q, want %q", specifier, got, want)
		}
	}
}

func TestWithBindingGuidance(t *testing.T) {
	binding := &model.TrustedSecurityBinding{Module: "auth", Export: "guard", Use: model.TrustedBindingUseAuthRouteMiddleware}
	if got := WithBindingGuidance("Message.", binding, "is trusted."); got != "Message. Configured binding auth#guard is trusted." {
		t.Errorf("unexpected message %q", got)
	}
	if got := WithBindingGuidance("Message.", nil, "is trusted."); got != "Message." {
		t.Errorf("unexpected message %q", got)
	}
}

func TestStripExpressionAndRequire(t *testing.T) {
	file := parse(t, "async function run() {}\nconst value = (require('fs') as any)!;\nconst other = require('a', 'b');\n")
	var initializers []*ast.Node
	for _, statement := range file.Statements.Nodes[1:] {
		initializers = append(initializers, statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0].Initializer())
	}
	stripped := StripExpression(initializers[0])
	if !IsRequireCall(stripped) || requireSpecifier(stripped) != "fs" {
		t.Errorf("expected the wrappers to be stripped down to require('fs'), got kind %v", stripped.Kind)
	}
	if IsRequireCall(initializers[1]) {
		t.Errorf("a require call with two arguments is not a require call")
	}
	if StripExpression(nil) != nil || IsRequireCall(nil) {
		t.Errorf("nil must stay nil")
	}
}

func TestDeclaredNameOf(t *testing.T) {
	file := parse(t, "class A { private readonly x = 1; 'quoted' = 2; [computed] = 3; #secret = 4; }\nconst { y } = {};\n")
	members := file.Statements.Nodes[0].Members()
	want := []*string{stringPointer("x"), stringPointer("quoted"), nil, stringPointer("#secret")}
	for index, member := range members {
		got := DeclaredNameOf(member)
		if (got == nil) != (want[index] == nil) || (got != nil && *got != *want[index]) {
			t.Errorf("member %d: got %v, want %v", index, got, want[index])
		}
	}
	pattern := file.Statements.Nodes[1].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
	if DeclaredNameOf(pattern) != nil {
		t.Errorf("a binding pattern name has no text")
	}
	if DeclaredNameOf(nil) != nil {
		t.Errorf("nil declaration has no name")
	}
}

func TestFindLexicalDeclaration(t *testing.T) {
	file := parse(t, `import { imported } from 'm';
const top = 'a';
let reassigned = 1;
var hoisted = 2;
function run(param, { destructured }, [first, , second]) {
  const inner = 'b';
  function nested() { var local = 2; return local; }
  use(top, reassigned, hoisted, imported, param, destructured, first, second, inner, missing, late, local);
  if (true) {
    var late = 3;
  }
  for (const loopConst of []) use(loopConst);
  try {} catch (caught) { use(caught); }
  switch (inner) { case 1: const cased = 1; use(cased); }
}
`)
	cases := []struct {
		name string
		kind LexicalDeclarationKind
		none bool
	}{
		{"top", LexicalDeclarationKindConst, false},
		{"reassigned", LexicalDeclarationKindOther, false},
		{"hoisted", LexicalDeclarationKindOther, false},
		{"imported", "", true},
		{"param", LexicalDeclarationKindOther, false},
		{"destructured", LexicalDeclarationKindOther, false},
		{"first", LexicalDeclarationKindOther, false},
		{"second", LexicalDeclarationKindOther, false},
		{"inner", LexicalDeclarationKindConst, false},
		{"missing", "", true},
		{"local", "", true},
		{"late", LexicalDeclarationKindOther, false},
		{"loopConst", LexicalDeclarationKindOther, false},
		{"caught", LexicalDeclarationKindOther, false},
		{"cased", LexicalDeclarationKindConst, false},
	}
	for _, testCase := range cases {
		identifiers := identifiersNamed(file, testCase.name)
		// The use inside `use(...)` is the last occurrence in source order for every name but the declarations.
		use := identifiers[len(identifiers)-1]
		if testCase.name == "late" {
			use = identifiers[0]
		}
		got := FindLexicalDeclaration(use)
		if testCase.none {
			if got != nil {
				t.Errorf("%s: expected no declaration, got %v", testCase.name, got.Kind)
			}
			continue
		}
		if got == nil || got.Kind != testCase.kind {
			t.Errorf("%s: got %v, want %v", testCase.name, got, testCase.kind)
		}
		if got != nil && got.Kind == LexicalDeclarationKindConst && got.Initializer == nil {
			t.Errorf("%s: a const declaration carries its initializer", testCase.name)
		}
	}
}

func TestBindingScopeOf(t *testing.T) {
	file := parse(t, `const top = 1;
function run() {
  var hoisted = 1;
  { var nested = 2; }
  { const inner = 3; use(inner, nested, hoisted, top, global); }
}
`)
	scopeKind := func(name string) ast.Kind {
		identifiers := identifiersNamed(file, name)
		scope := BindingScopeOf(identifiers[len(identifiers)-1])
		if scope == nil {
			return ast.KindUnknown
		}
		return scope.Kind
	}
	if got := scopeKind("inner"); got != ast.KindBlock {
		t.Errorf("inner: got %v, want the block", got)
	}
	// `var` hoists out of its block, to the function whose hoisted-var walk finds it.
	if got := scopeKind("nested"); got != ast.KindFunctionDeclaration {
		t.Errorf("nested: got %v, want the function", got)
	}
	if got := scopeKind("hoisted"); got != ast.KindFunctionDeclaration {
		t.Errorf("hoisted: got %v, want the function", got)
	}
	if got := scopeKind("top"); got != ast.KindSourceFile {
		t.Errorf("top: got %v, want the source file", got)
	}
	if got := scopeKind("global"); got != ast.KindUnknown {
		t.Errorf("global: got %v, want no scope", got)
	}
}

func TestLexicalLookupsInALongFunctionDoNotStall(t *testing.T) {
	const statements = 9000
	file := parse(t, "function save(input) {\n"+strings.Repeat("  send(input.name, `${input.id}`);\n", statements)+"}\n")
	started := time.Now()
	for _, called := range identifiersNamed(file, "send") {
		if found := FindLexicalDeclaration(called); found != nil {
			t.Fatalf("an undeclared name resolved to %+v", found)
		}
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("%d lookups took %s", statements, elapsed)
	}
}

func TestBodyOfAndTypeAnnotationOf(t *testing.T) {
	file := parse(t, "function f(a: string): number { return 1; }\ndeclare function g(): void;\nconst h = 1;\ninterface I { m(): void; p: string }\n")
	function := file.Statements.Nodes[0]
	if BodyOf(function) == nil || TypeAnnotationOf(function) == nil {
		t.Errorf("function f has a body and a return type")
	}
	if BodyOf(file.Statements.Nodes[1]) != nil {
		t.Errorf("an overload has no body")
	}
	if BodyOf(file.Statements.Nodes[2]) != nil {
		t.Errorf("a variable statement has no body")
	}
	parameter := function.Parameters()[0]
	if TypeAnnotationOf(parameter) == nil {
		t.Errorf("parameter a is annotated")
	}
	if TypeAnnotationOf(file.Statements.Nodes[2]) != nil {
		t.Errorf("a statement carries no annotation")
	}
	members := file.Statements.Nodes[3].Members()
	if BodyOf(members[0]) != nil || TypeAnnotationOf(members[0]) == nil || TypeAnnotationOf(members[1]) == nil {
		t.Errorf("interface members: method signature has no body but a return type, property has a type")
	}
}

func TestBindingOfReparsedCast(t *testing.T) {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/project/file.js", Path: "/project/file.js"},
		"const fs = /** @type {any} */ (require('node:fs'));\n", core.ScriptKindJS)
	declaration := file.Statements.Nodes[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
	binding := bindingOf(declaration)
	if binding == nil || binding.Module != "fs" || binding.Exported == nil || *binding.Exported != "*" {
		t.Errorf("expected the whole fs module through the JSDoc cast, got %+v", binding)
	}
}
