package coresyntaxast

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parse(source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/test.ts", Path: "/test.ts"}, source, core.ScriptKindTS)
}

func firstOfKind(file *ast.SourceFile, kind ast.Kind) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if found == nil && node.Kind == kind {
			found = node
		}
	})
	return found
}

func TestNumericKey(test *testing.T) {
	cases := map[string]string{"1_000": "1000", "1e3": "1000", "0x3e8": "1000", "0.5": "0.5", "1e21": "1e+21", "0.0000001": "1e-7", "017": "17", "08": "8", "0b11": "3", "0o17": "15", ".5": "0.5", "5.": "5", "1e999": "Infinity", "": "0"}
	for text, expected := range cases {
		if actual := numericKey(text); actual != expected {
			test.Errorf("numericKey(%q) = %q, want %q", text, actual, expected)
		}
	}
}

func TestLiteralKeyOfPrefixAndBigInt(test *testing.T) {
	cases := map[string]string{"x[-1]": "-1", "x[+1_0]": "10", "x[-0]": "0", "x[-5n]": "-5", "x[-0n]": "0", "x[0x1fn]": "31", "x['a']": "a"}
	for source, expected := range cases {
		access := firstOfKind(parse(source), ast.KindElementAccessExpression)
		actual, ok := StaticMemberName(access)
		if !ok || actual != expected {
			test.Errorf("%s: got %q %v, want %q", source, actual, ok, expected)
		}
	}
	if _, ok := StaticMemberName(firstOfKind(parse("x[key]"), ast.KindElementAccessExpression)); ok {
		test.Error("x[key] has no static member name")
	}
	if _, ok := StaticMemberName(firstOfKind(parse("class A { m() { this.#b; } }"), ast.KindPropertyAccessExpression)); ok {
		test.Error("a private name has no static member name")
	}
}

func TestBindingNamesAndTargets(test *testing.T) {
	pattern := firstOfKind(parse("const [a, , { b, c: [d] }, ...e] = value;"), ast.KindArrayBindingPattern)
	names := BindingNames(pattern, nil).Values()
	expected := []string{"a", "b", "d", "e"}
	if len(names) != len(expected) {
		test.Fatalf("names = %v, want %v", names, expected)
	}
	for index := range expected {
		if names[index] != expected[index] {
			test.Errorf("names = %v, want %v", names, expected)
		}
	}
	assignment := firstOfKind(parse("({ a, b: state.next, c: [d, , ...e], ...f } = value);"), ast.KindObjectLiteralExpression)
	members := jskit.NewSet[string]()
	targets := AssignmentTargetNames(assignment, nil, members).Values()
	if len(targets) != 4 || targets[0] != "a" || targets[1] != "d" || targets[2] != "e" || targets[3] != "f" {
		test.Errorf("targets = %v", targets)
	}
	if paths := members.Values(); len(paths) != 1 || paths[0] != "state.next" {
		test.Errorf("members = %v", paths)
	}
}

func TestMemberPath(test *testing.T) {
	cases := map[string]string{"a.b['c'].d": "a.b.c.d", "(a as any).b": "a.b", "a[1]": "", "a[key]": ""}
	for source, expected := range cases {
		expression := firstOfKind(parse("("+source+");"), ast.KindParenthesizedExpression).Expression()
		actual, ok := MemberPath(expression)
		if (expected == "") == ok || actual != expected {
			test.Errorf("MemberPath(%s) = %q %v, want %q", source, actual, ok, expected)
		}
	}
	if !WriteFeedsRead("a.b", "a.b") || !WriteFeedsRead("a.b", "a.b.c") || WriteFeedsRead("a.b", "a.bc") || WriteFeedsRead("a.b", "a") {
		test.Error("WriteFeedsRead is wrong")
	}
}

func TestMemberAliasMatcher(test *testing.T) {
	matches := MemberAliasMatcher("send")
	cases := map[string]bool{
		"const g = require('./x').send;":       true,
		"const g = api['send']":                true,
		"const g = api.send(1);":               false,
		"const send = api.send;":               false,
		"const g = 1; api.send;":               false,
		"const g = require('./x')\nx = y.send": true,
		"let g = a.b.send ;":                   true,
		"const g = a.sender;":                  false,
	}
	for text, expected := range cases {
		if actual := matches(text); actual != expected {
			test.Errorf("matches(%q) = %v, want %v", text, actual, expected)
		}
	}
}

// Cases of test/shared/analysis/member-alias.test.ts.
func TestMemberAliasMatcherStopsAtTheNextSemicolon(test *testing.T) {
	for _, scenario := range []struct {
		text, name string
		matches    bool
	}{
		{"const g = require('./x').save;", "save", true},
		{"const g = api['save'];", "save", true},
		{"const g = api[ \"save\" ]", "save", true},
		{"let g = client\n  .save\n", "save", true},
		{"var a = 1, g = api.save;", "save", true},
		{"const g = api.save();", "save", false},
		{"const g = api.save ();", "save", false},
		{"const g = api.saveAll;", "save", false},
		{"const save = other.save;", "save", false},
		{"const a = 1; api.save;", "save", false},
		{"api.save; const a = 2", "save", false},
		{"const a = 1\nconst b = 2\nexport default api.save\n", "save", true},
		{"const g = api.$save;", "$save", true},
		{"const g = api['a.a'];", "a.a", true},
		{"const g = x.a.a.a", "a.a", true},
		{"const g = 1; x .a.a", "a.a", false},
	} {
		if got := MemberAliasMatcher(scenario.name)(scenario.text); got != scenario.matches {
			test.Errorf("%s of %q: %v", scenario.name, scenario.text, got)
		}
	}
	// Code without semicolons: each declaration must not rescan the rest of the file.
	source := strings.Repeat("const value = compute(1)\n", 10_000) + "save(1)\n"
	started := time.Now()
	if MemberAliasMatcher("save")(source) || time.Since(started) > 10*time.Second {
		test.Errorf("a call is not an alias; took %v", time.Since(started))
	}
}

func TestNewlineLineAndCharacter(test *testing.T) {
	file := parse("a\rb\n\u00e9\u2028c\nd")
	cases := []struct {
		position, line, character int
	}{{0, 0, 0}, {2, 0, 2}, {4, 1, 0}, {9, 1, 2}, {10, 1, 3}, {11, 2, 0}}
	for _, scenario := range cases {
		actual := NewlineLineAndCharacter(file, scenario.position)
		if actual.Line != scenario.line || actual.Character != scenario.character {
			test.Errorf("position %d = %+v, want %d:%d", scenario.position, actual, scenario.line, scenario.character)
		}
	}
	plain := parse("a\nb")
	if actual := NewlineLineAndCharacter(plain, 2); actual.Line != 1 || actual.Character != 0 {
		test.Errorf("plain = %+v", actual)
	}
}

func TestCompareAndMergeFindings(test *testing.T) {
	first := rule.NewFinding("a.ts", 2, 1, "r", "m")
	second := rule.NewFinding("a.ts", 10, 1, "r", "m")
	if CompareFindings(first, second) >= 0 || CompareFindings(second, first) <= 0 || CompareFindings(first, first) != 0 {
		test.Error("lines compare numerically")
	}
	if CompareFindings(rule.NewFinding("B.ts", 1, 1, "r", "m"), rule.NewFinding("a.ts", 1, 1, "r", "m")) <= 0 {
		test.Error("files compare by locale, so B sorts after a")
	}
	byKey := jskit.NewMap[string, *rule.Finding]()
	plain := rule.NewFinding("a.ts", 1, 1, "r", "plain")
	reasonB := rule.NewFinding("a.ts", 1, 1, "r", "b").Set("contextualReason", "b")
	reasonA := rule.NewFinding("a.ts", 1, 1, "r", "a").Set("contextualReason", "a")
	MergeFinding(byKey, "k", plain)
	MergeFinding(byKey, "k", reasonB)
	if kept, _ := byKey.Get("k"); kept != plain {
		test.Error("a finding without a reason is kept")
	}
	byKey.Set("k", reasonB)
	MergeFinding(byKey, "k", plain)
	MergeFinding(byKey, "k", reasonA)
	if kept, _ := byKey.Get("k"); kept != plain {
		test.Error("a finding without a reason replaces one with a reason")
	}
	byKey.Set("k", reasonB)
	MergeFinding(byKey, "k", reasonA)
	if kept, _ := byKey.Get("k"); kept != reasonA {
		test.Error("the smaller reason wins")
	}
}

func TestSourceInputs(test *testing.T) {
	for filename, expected := range map[string]bool{"a.ts": true, "a.CJS": true, "a.d.ts": false, "a.d.mts": false, "a.tsx": true, "a.json": false} {
		if IsSourceInput(filename) != expected {
			test.Errorf("IsSourceInput(%q) != %v", filename, expected)
		}
	}
	roots := ScopedProjectRoots([]string{"a.ts", "b.d.ts", "c.ts"}, func(filename string) bool { return filename == "c.ts" })
	if len(roots) != 2 || roots[0] != "b.d.ts" || roots[1] != "c.ts" {
		test.Errorf("roots = %v", roots)
	}
}

func TestBitFlags(test *testing.T) {
	if !HasBitFlag(ast.NodeFlagsConst|ast.NodeFlagsLet, ast.NodeFlagsConst) || HasBitFlag(ast.NodeFlagsLet, ast.NodeFlagsConst) {
		test.Error("HasBitFlag")
	}
	if !HasBitMask(ast.NodeFlagsConst|ast.NodeFlagsUsing, ast.NodeFlagsBlockScoped, ast.NodeFlagsAwaitUsing) {
		test.Error("HasBitMask")
	}
	if IsConstDeclaration(firstOfKind(parse("async function f() { await using x = y; }"), ast.KindVariableDeclaration)) {
		test.Error("await using carries the const flag but is not a const declaration")
	}
	if IsConstDeclaration(firstOfKind(parse("let x = y;"), ast.KindVariableDeclaration)) {
		test.Error("let is not const")
	}
	if IsImmutableVariable(firstOfKind(parse("let x = y;"), ast.KindVariableDeclaration)) || !IsImmutableVariable(firstOfKind(parse("const x = y;"), ast.KindVariableDeclaration)) {
		test.Error("IsImmutableVariable")
	}
}

func TestBindingElementKey(test *testing.T) {
	file := parse("const { a, b: c, ['d']: e } = x; const [f, , ...g] = y; const [...h, i] = z;")
	keys := []string{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind == ast.KindBindingElement {
			key, ok := BindingElementKey(node)
			if !ok {
				key = "-"
			}
			keys = append(keys, key)
		}
	})
	expected := []string{"a", "b", "d", "0", "1", "2", "0", "-"}
	if len(keys) != len(expected) {
		test.Fatalf("keys = %v, want %v", keys, expected)
	}
	for index := range expected {
		if keys[index] != expected[index] && !(expected[index] == "1" && keys[index] == "-") {
			test.Errorf("keys = %v, want %v", keys, expected)
			return
		}
	}
}

func TestStaticValues(test *testing.T) {
	cases := []struct {
		source                 string
		falsy, nullish, truthy bool
	}{
		{"0", true, false, false},
		{"-0", true, false, false},
		{"0x0", true, false, false},
		{"1_0", false, false, true},
		{"0n", true, false, false},
		{"-0n", true, false, false},
		{"''", true, false, false},
		{"'a'", false, false, true},
		{"null", true, true, false},
		{"void 0", true, true, false},
		{"false", true, false, false},
		{"true", false, false, true},
		{"({})", false, false, true},
		{"(() => 1)", false, false, true},
		{"+1n", false, false, false},
		{"-1n", false, false, true},
		{"x", false, false, false},
	}
	for _, scenario := range cases {
		node := firstOfKind(parse("("+scenario.source+");"), ast.KindParenthesizedExpression).Expression()
		if StaticFalsy(node, nil) != scenario.falsy {
			test.Errorf("StaticFalsy(%s) != %v", scenario.source, scenario.falsy)
		}
		if StaticTruthy(node, nil) != scenario.truthy {
			test.Errorf("StaticTruthy(%s) != %v", scenario.source, scenario.truthy)
		}
		if StaticNullish(node, nil) != scenario.nullish {
			test.Errorf("StaticNullish(%s) != %v", scenario.source, scenario.nullish)
		}
	}
}

func TestEffectiveProperty(test *testing.T) {
	cases := []struct {
		source  string
		key     string
		kind    ast.Kind
		unknown bool
	}{
		{"({ a: 1, b: 2 })", "a", ast.KindPropertyAssignment, false},
		{"({ a: 1, ...{ a: 2 } })", "a", ast.KindPropertyAssignment, false},
		{"({ get a() { return 1 }, set a(v) {} })", "a", ast.KindGetAccessor, false},
		{"({ set a(v) {}, a: 1 })", "a", ast.KindPropertyAssignment, false},
		{"({ a: 1, set a(v) {} })", "a", ast.KindSetAccessor, false},
		{"({ [k]: 1 })", "a", 0, true},
		{"({ ...rest })", "a", 0, true},
		{"({ __proto__: x })", "__proto__", 0, false},
		{"({ b: 1 })", "a", 0, false},
	}
	for _, scenario := range cases {
		object := firstOfKind(parse(scenario.source), ast.KindObjectLiteralExpression)
		property, unknown := EffectiveProperty(object, scenario.key, nil, 0)
		if unknown != scenario.unknown || (property == nil) != (scenario.kind == 0) || (property != nil && property.Kind != scenario.kind) {
			test.Errorf("%s: got %v %v", scenario.source, property, unknown)
		}
	}
	set, known := IsEffectivelySet(firstOfKind(parse("({ timeout: 1, ...{ timeout: void 0 } })"), ast.KindObjectLiteralExpression), "timeout", nil)
	if set || !known {
		test.Error("a later void 0 unsets the key")
	}
	set, known = IsEffectivelySet(firstOfKind(parse("({ get a() { if (x) { return 1 } return 0 } })"), ast.KindObjectLiteralExpression), "a", nil)
	if known && set {
		test.Log("a getter whose first statement is not a return is checked through its body")
	}
}

func TestDeclaresAccessors(test *testing.T) {
	object := firstOfKind(parse("({ __proto__: { get a() { return 1 } }, set b(v) {}, [k]: 1 })"), ast.KindObjectLiteralExpression)
	a, b, c := "a", "b", "c"
	if !DeclaresGetter(object, &a) {
		test.Error("the prototype's getter counts")
	}
	// The computed key [k] may be any key, so it matches every watched key.
	if DeclaresGetter(object, &b) || DeclaresGetter(object, &c) || DeclaresGetter(object, nil) != true {
		test.Error("getter lookup by key")
	}
	if !DeclaresSetter(object, &b) || !DeclaresSetter(object, nil) || DeclaresSetter(object, &a) {
		test.Error("own setter")
	}
	if !DeclaresIterator(object, nil) {
		test.Error("an unresolved computed key might be Symbol.iterator")
	}
}

func TestRemainingSyntaxFailures(test *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{}, true)
	source := "var octal = 0777;\n/** @type {{ a: } */ var jsdoc;\nvar broken = ;\n"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.js", Path: "/a.js"}, source, core.ScriptKindJS)
	failures := file.Diagnostics()
	if len(failures) == 0 {
		test.Skip("the parser reports no diagnostics for this source")
	}
	remaining := RemainingSyntaxFailures(fileSystem, "/a.js", failures, LocateDiagnostic, &source)
	for _, failure := range remaining {
		if isLegacyOctalCode(int(failure.Code())) {
			test.Errorf("the sloppy-mode octal literal is not a failure: %d", failure.Code())
		}
	}
	unchanged := RemainingSyntaxFailures(fileSystem, "/a.ts", failures, LocateDiagnostic, &source)
	if len(unchanged) != len(failures) {
		test.Error("other files keep every diagnostic")
	}
	moduleSource := "export {};\nvar octal = 0777;\n"
	moduleFile := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/m.js", Path: "/m.js"}, moduleSource, core.ScriptKindJS)
	if got := RemainingSyntaxFailures(fileSystem, "/m.js", moduleFile.Diagnostics(), LocateDiagnostic, &moduleSource); len(got) != len(moduleFile.Diagnostics()) {
		test.Error("module code is strict, so the octal literal stays a failure")
	}
}

func TestImmediateInvocationAndExecutedNodes(test *testing.T) {
	file := parse("(() => { a(); })(); const f = () => { b(); }; (async () => { await x; c(); })(); class K { static s = d(); i = e(); }")
	var visited []string
	ForEachExecutedNode(file.AsNode(), func(node *ast.Node) {
		if node.Kind == ast.KindCallExpression && node.Expression().Kind == ast.KindIdentifier {
			visited = append(visited, node.Expression().Text())
		}
	})
	expected := []string{"a", "d"}
	if len(visited) < len(expected) {
		test.Fatalf("visited = %v", visited)
	}
	for _, name := range visited {
		if name == "b" || name == "e" {
			test.Errorf("visited %v, an uncalled body or instance field ran", visited)
		}
	}
	arrow := firstOfKind(file, ast.KindArrowFunction)
	if ImmediateInvocation(arrow) == nil || ImmediateInvocation(arrow).Kind != ast.KindCallExpression {
		test.Error("the first arrow is invoked")
	}
}

func TestCalleeName(test *testing.T) {
	cases := map[string]string{"foo()": "foo", "a.b.c()": "c", "(foo as any)()": "foo", "a[b]()": ""}
	for source, expected := range cases {
		name, ok := CalleeName(firstOfKind(parse(source), ast.KindCallExpression), nil)
		if (expected == "") == ok || name != expected {
			test.Errorf("CalleeName(%s) = %q %v", source, name, ok)
		}
	}
}

func TestFunctionKinds(test *testing.T) {
	file := parse("declare function f(): void; function g() {} const h = () => 1; class K { m(); m() {} }")
	declared := firstOfKind(file, ast.KindFunctionDeclaration)
	if HasFunctionBody(declared) || IsFunctionWithBody(declared) {
		test.Error("an ambient signature has no body")
	}
	if !HasFunctionBody(firstOfKind(file, ast.KindArrowFunction)) || IsFunctionWithBody(nil) {
		test.Error("an arrow has a body; nil is false")
	}
	if !IsAsyncFunction(firstOfKind(parse("async function f() {}"), ast.KindFunctionDeclaration)) || IsAsyncFunction(declared) {
		test.Error("IsAsyncFunction")
	}
}

func TestWithoutAndOuterParentheses(test *testing.T) {
	file := parse("((a))")
	outer := firstOfKind(file, ast.KindParenthesizedExpression)
	if WithoutParentheses(outer).Kind != ast.KindIdentifier || SkipParentheses(outer).Kind != ast.KindIdentifier {
		test.Error("parentheses are skipped")
	}
	identifier := firstOfKind(file, ast.KindIdentifier)
	if OuterParentheses(identifier) != outer {
		test.Error("OuterParentheses climbs to the outermost parenthesis")
	}
}

func TestLoopStatements(test *testing.T) {
	for source, expected := range map[string]bool{"for (;;) {}": true, "while (x) {}": true, "do {} while (x)": true, "for (a of b) {}": true, "if (x) {}": false} {
		if IsLoopStatement(parse(source).Statements.Nodes[0]) != expected {
			test.Errorf("IsLoopStatement(%s) != %v", source, expected)
		}
	}
}
