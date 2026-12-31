package taint

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseSource(source string) *ast.SourceFile {
	const name = "/taint.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
}

func firstExpression(file *ast.SourceFile) *ast.Node {
	return file.Statements.Nodes[0].Expression()
}

func TestFilenamePatternAndKeyRegexes(t *testing.T) {
	for _, example := range []struct {
		literal string
		want    bool
	}{
		{`/^[a-z0-9_-]+\.(png|jpg)$/i`, true},
		{`/^[A-Za-z0-9_]+\.[a-z]+\+$/`, false},
		{`/^[a-z]+$/`, true},
		{`/^[a-z.]+$/`, false},
		{`/^\w{1,8}\.txt$/`, true},
		{`/^(a|b)+$/`, false},
		{`/^(ab)+$/`, true},
		{`/^[a-z]+\.[a-z0-9]+$/`, true},
		{`/^[a-z]+\.[a-z]+\+$/`, false},
		{`/^[a-z]+\.$/`, false},
		{`/^a\/b$/`, false},
		{`/[a-z]+$/`, false},
	} {
		expression := firstExpression(parseSource(example.literal + ";"))
		if got := isFilenamePattern(expression); got != example.want {
			t.Errorf("isFilenamePattern(%s) = %t, want %t", example.literal, got, example.want)
		}
	}
	for _, example := range []struct {
		text         string
		portable     bool
		reservedName bool
	}{
		{"report.pdf", true, false},
		{"a\n", false, false},
		{"CON", true, true},
		{"con.txt", true, true},
		{"CON\n", false, false},
		{"console", true, false},
		{"a..b", false, false},
		{"LPT9", true, true},
	} {
		if got := portableFilenameKey.Test(example.text); got != example.portable {
			t.Errorf("portableFilenameKey(%q) = %t, want %t", example.text, got, example.portable)
		}
		if got := reservedWindowsName.Test(example.text); got != example.reservedName {
			t.Errorf("reservedWindowsName(%q) = %t, want %t", example.text, got, example.reservedName)
		}
	}
	for _, example := range []struct {
		name string
		want bool
	}{{"a.cjs", true}, {"a.MTS", true}, {"a.js", false}, {"a.ts", false}, {"a.cts\n", false}} {
		if got := moduleOrCommonJsFileName.Test(example.name); got != example.want {
			t.Errorf("moduleOrCommonJsFileName(%q) = %t, want %t", example.name, got, example.want)
		}
	}
}

func TestExcludesFilenamePart(t *testing.T) {
	isSubject := func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == "name" }
	for _, example := range []struct {
		source string
		truth  bool
		part   string
		want   bool
	}{
		{`name.includes("/")`, false, "/", true},
		{`name.includes("/")`, true, "/", false},
		{`name.includes("/")`, false, "\\", false},
		{`name.includes(".")`, false, "..", true},
		{`name.indexOf("/") < 0`, true, "/", true},
		{`name.indexOf("/") >= 0`, false, "/", true},
		{`name.indexOf("/") > 0`, true, "/", false},
		{`name.indexOf("/") === -1`, true, "/", true},
		{`name.indexOf("/") == -1`, true, "/", true},
		{`name.indexOf("/") !== -1`, false, "/", true},
		{`name.indexOf("/") != -1`, false, "/", true},
		{`name.indexOf("/") > -1`, false, "/", true},
		{`name.indexOf("/") < -1`, true, "/", false},
		{`name.indexOf("/") === 2`, true, "/", false},
		{`name !== ".."`, true, "..", true},
		{`".." !== name`, true, "..", true},
		{`name === ".."`, false, "..", true},
		{`name === ".."`, true, "..", false},
		{`name !== ".."`, true, "/", false},
		{`other !== ".."`, true, "..", false},
		{`name.indexOf("/", 1) === -1`, true, "/", false},
	} {
		condition := firstExpression(parseSource(example.source + ";"))
		if got := ExcludesFilenamePart(condition, example.truth, example.part, isSubject); got != example.want {
			t.Errorf("ExcludesFilenamePart(%s, %t, %q) = %t, want %t", example.source, example.truth, example.part, got, example.want)
		}
	}
}

func TestStableDeclarationKind(t *testing.T) {
	file := parseSource("function f(a) {}\nconst b = 1;\nlet c = 2;\nlet d;\nvar e = 3;\nconst { g } = x;\nlet { h } = x;\nclass K {}\n")
	declarationOf := func(statementIndex int) *ast.Node {
		statement := file.Statements.Nodes[statementIndex]
		if ast.IsFunctionDeclaration(statement) {
			return statement.Parameters()[0]
		}
		if ast.IsVariableStatement(statement) {
			return statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
		}
		return statement
	}
	bindingNameOf := func(statementIndex int) *ast.Node {
		return declarationOf(statementIndex).Name().AsBindingPattern().Elements.Nodes[0]
	}
	for _, example := range []struct {
		declaration *ast.Node
		want        string
	}{
		{declarationOf(0), "fixed"},
		{declarationOf(1), "fixed"},
		{declarationOf(2), "let"},
		{declarationOf(3), ""},
		{declarationOf(4), ""},
		{bindingNameOf(5), "fixed"},
		{bindingNameOf(6), "let"},
		{declarationOf(7), ""},
	} {
		if got := StableDeclarationKind(example.declaration); got != example.want {
			t.Errorf("StableDeclarationKind(%v) = %q, want %q", example.declaration.Kind, got, example.want)
		}
	}
}

func TestGuardBoundary(t *testing.T) {
	file := parseSource(`
function outer() {
  const value = 1;
  const arrow = () => { use(value); };
  const expression = function () { const inner = () => { use(value); }; };
  function declared() { use(value); }
}
const topLevel = 1;
const topArrow = () => { use(topLevel); };
`)
	var functions []*ast.Node
	var declarations = map[string]*ast.Node{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			functions = append(functions, node)
		}
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) {
			declarations[node.Name().Text()] = node
		}
	})
	outer := functions[0]
	arrow := declarations["arrow"].Initializer()
	expression := declarations["expression"].Initializer()
	inner := declarations["inner"].Initializer()
	declared := functions[4]
	if !ast.IsFunctionDeclaration(declared) || declared.Name().Text() != "declared" {
		t.Fatalf("unexpected function order")
	}
	topArrow := declarations["topArrow"].Initializer()
	for _, example := range []struct {
		name        string
		declaration *ast.Node
		function    *ast.Node
		want        *ast.Node
	}{
		{"own arrow in declaring function", declarations["value"], arrow, outer},
		{"nested arrow and function expression", declarations["value"], inner, outer},
		{"declared function keeps itself", declarations["value"], declared, declared},
		{"function expression", declarations["value"], expression, outer},
		{"top level binding has no declaring function", declarations["topLevel"], topArrow, topArrow},
		{"declaring function itself", declarations["value"], outer, outer},
	} {
		if got := GuardBoundary(example.declaration, example.function); got != example.want {
			t.Errorf("%s: GuardBoundary returned another function", example.name)
		}
	}
}

func TestOnlyRegexCalls(t *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"const pattern = /a/; pattern.test(x); pattern.exec(y);", true},
		{"const pattern = /a/; pattern.test(x); const alias = pattern;", false},
		{"const pattern = /a/; pattern.lastIndex = 0;", false},
		{"const pattern = /a/; pattern.test;", false},
		{"const pattern = /a/; pattern.test(x); call(pattern);", false},
		{"export const pattern = /a/; pattern.test(x);", false},
		{"const pattern = /a/; function f() { return pattern.exec(x); }", true},
		{"const pattern = /a/; const options = { pattern: 1 }; pattern.test(x);", true},
		{"const pattern = /a/; function f(pattern: string) { return pattern; } pattern.test(x);", true},
		{"const pattern = /a/; const options = { pattern };", false},
		{"const pattern = /a/; export { pattern as other };", false},
		{"const { pattern } = source; pattern.test(x);", true},
	} {
		file, typeChecker := buildProgram(t, example.source)
		var declaration *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if declaration == nil && ast.IsVariableDeclaration(node) {
				declaration = node
			}
		})
		if got := OnlyRegexCalls(declaration, typeChecker); got != example.want {
			t.Errorf("OnlyRegexCalls(%q) = %t, want %t", example.source, got, example.want)
		}
	}
}

func TestMemberAndExportReads(t *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"list.includes(x)", true},
		{"list.push(x)", false},
		{"list.length", true},
		{"list[0]", true},
		{"list['at']", true},
		{"list[method]", false},
		{"list.includes.call(list, x)", false},
		{"list.length = 0", false},
		{"delete list.length", false},
		{"(list.length)", true},
	} {
		file := parseSource(example.source + ";")
		var access *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if access == nil && ast.IsIdentifier(node) && node.Text() == "list" {
				access = tsx.Parent(node)
			}
		})
		if got := isMemberRead(access); got != example.want {
			t.Errorf("isMemberRead(%q) = %t, want %t", example.source, got, example.want)
		}
	}
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"module.exports = list", true},
		{"exports.names = list", true},
		{"module.exports = { list }", true},
		{"module.exports = { names: list }", true},
		{"other.exports = list", false},
		{"module.exports = { [list]: 1 }", false},
		{"value = list", false},
		{"exports = list", false},
	} {
		file := parseSource(example.source + ";")
		var reference *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsIdentifier(node) && node.Text() == "list" {
				reference = node
			}
		})
		if got := isCommonJsExportValue(reference); got != example.want {
			t.Errorf("isCommonJsExportValue(%q) = %t, want %t", example.source, got, example.want)
		}
	}
}

func TestIsMapRead(t *testing.T) {
	for source, want := range map[string]bool{
		"map.has(x)":        true,
		"map.get(x)":        true,
		"map.set(x, 1)":     false,
		"map.get":           false,
		"call(map.get(x))":  true,
		"const alias = map": false,
	} {
		file := parseSource(source + ";")
		var reference *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if reference == nil && ast.IsIdentifier(node) && node.Text() == "map" {
				reference = node
			}
		})
		if got := isMapRead(reference, nil); got != want {
			t.Errorf("isMapRead(%q) = %t, want %t", source, got, want)
		}
	}
}
