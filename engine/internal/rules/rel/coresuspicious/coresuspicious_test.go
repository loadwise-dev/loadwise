package coresuspicious

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestInvalidTypeofComparisonOutcomes(t *testing.T) {
	const source = `export function compare(value) {
		if (typeof value !== 'strnig') return 1;
		if ('strnig' != typeof value) return 2;
		if (typeof value == 'strnig') return 3;
		if ('strnig' === typeof value) return 4;
		if (typeof value !== 'string') return 5;
		switch (typeof value) { case 'strnig': return 6; }
	}`
	const filename = "compare.js"
	project := testprogram.New(t, map[string]string{filename: source})
	context := rule.NewContext(nil, project.Engine, project.File(t, filename), "rel")
	expected := map[int]string{2: "always true", 3: "always true", 4: "can never match", 5: "can never match", 7: "can never match"}
	for _, finding := range CheckSuspiciousLogic(context, filename) {
		line := finding.Line()
		outcome, ok := expected[line]
		if !ok || finding.RuleID() != "invalid-typeof-comparison" || !strings.Contains(finding.String("message"), outcome) {
			t.Errorf("line %d: unexpected finding %q", line, finding.String("message"))
		}
		delete(expected, line)
	}
	if len(expected) != 0 {
		t.Errorf("missing comparisons: %v", expected)
	}
}

func TestNanComparisonRespectsCompilerCoverage(t *testing.T) {
	const comparisons = `export function invalid(value) {
		return value === NaN ||
			value == Number.NaN ||
			Number["NaN"] !== value ||
			globalThis.NaN != value;
	}
	export function local(value, Number, globalThis) {
		return value === Number.NaN || globalThis.NaN !== value || Number.isNaN(value);
	}`
	project := testprogram.New(t, map[string]string{
		"checked.ts": comparisons,
		"checked.js": "// @ts-check\n" + comparisons,
		"plain.js":   comparisons,
	})
	for filename, expected := range map[string][]int{
		"checked.ts": {3, 4, 5},
		"checked.js": {4, 5, 6},
		"plain.js":   {2, 3, 4, 5},
	} {
		context := rule.NewContext(nil, project.Engine, project.File(t, filename), "rel")
		var lines []int
		for _, finding := range CheckSuspiciousLogic(context, filename) {
			if finding.String("ruleId") != "nan-comparison" {
				t.Errorf("%s: unexpected rule %s", filename, finding.String("ruleId"))
			}
			lines = append(lines, finding.Line())
		}
		if !slices.Equal(lines, expected) {
			t.Errorf("%s: got comparisons on lines %v, want %v", filename, lines, expected)
		}
	}
}

func parseSource(source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/test.ts", Path: "/test.ts"}, source, core.ScriptKindTS)
}

func nodesOfKind(file *ast.SourceFile, kind ast.Kind) []*ast.Node {
	var found []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind == kind {
			found = append(found, node)
		}
	})
	return found
}

func TestBundlePatternsMatchLikeJavaScript(t *testing.T) {
	cases := []struct {
		name    string
		pattern interface{ Test(string) bool }
		text    string
		want    bool
	}{
		{"banner with version", bundleVersion, "/*! lib v1.2.3 */", true},
		{"banner after a no-break space", bundleVersion, "/*!\u00a0lib v1.2.3 */", true},
		{"banner after a vertical tab", bundleVersion, "/*!\vlib v1.2.3 */", true},
		{"banner without a version", bundleVersion, "/*! lib */", false},
		{"license notice", bundleLicenseNotice, "/*! For license information please see main.js.LICENSE.txt */", true},
		{"license notice with a query", bundleLicenseNotice, "/*! For license information please see main.js.LICENSE.txt?x=1 */", true},
		{"license prose", bundleLicenseNotice, "/*! For license information please read the file */", false},
		{"javascript file", javaScriptFile, "src/a.MJS", true},
		{"typescript file", javaScriptFile, "src/a.ts", false},
		{"jsx file", javascriptFile, "src/a.jsx", true},
		{"checked pragma", typeCheckPragma, "// @ts-check\nconst a = 1", true},
		{"block pragma", typeCheckPragma, "/*   @ts-check */", true},
		{"unchecked", typeCheckPragma, "// @ts-nocheck", false},
		{"fixture folder", fixtureFolder, "src/__fixtures__/a.ts", true},
		{"not a fixture", fixtureFolder, "src/fixturesish/a.ts", false},
	}
	for _, testCase := range cases {
		if got := testCase.pattern.Test(testCase.text); got != testCase.want {
			t.Errorf("%s: matched %q = %v, want %v", testCase.name, testCase.text, got, testCase.want)
		}
	}
}

func TestUnreachableRunSkipsHoistedDeclarationsAndCaseBreaks(t *testing.T) {
	file := parseSource(`
function a() {
  return 1;
  function hoisted() {}
  var later;
  type Alias = string;
  interface Shape {}
  ;
  const kept = 2;
  use(kept);
}
function b(value: number) {
  switch (value) {
    case 1:
      return 1;
      break;
    default:
      throw new Error('x');
  }
}
function c() {
  throw 1;
  let value = 2;
}
`)
	blocks := nodesOfKind(file, ast.KindBlock)
	// Blocks in source order: function a, function hoisted, function b, the case block's throw block, function c.
	run := unreachableRun(containerStatements(blocks[0]))
	if run == nil || len(run.unreachable) != 2 || exitWord(run.exit) != "return" {
		t.Fatalf("function a: got %+v", run)
	}
	if run.unreachable[0].Kind != ast.KindVariableStatement {
		t.Errorf("first unreachable statement is a %v, want the const declaration", run.unreachable[0].Kind)
	}
	for _, clause := range nodesOfKind(file, ast.KindCaseClause) {
		if run := unreachableRun(containerStatements(clause)); run != nil {
			t.Errorf("a break after return in a case clause is reported: %+v", run)
		}
	}
	last := blocks[len(blocks)-1]
	run = unreachableRun(containerStatements(last))
	if run == nil || exitWord(run.exit) != "throw" || len(run.unreachable) != 1 {
		t.Errorf("function c: got %+v", run)
	}
	if containerStatements(nodesOfKind(file, ast.KindIdentifier)[0]) != nil {
		t.Error("an identifier holds no statements")
	}
}

func TestAssignmentInConditionOnlyReportsComparableRightSides(t *testing.T) {
	cases := map[string]bool{
		"if (a = 1) {}":                 true,
		"if (a = b) {}":                 true,
		"if (a = b.c) {}":               true,
		"if (a = f()) {}":               false,
		"if ((a = 1)) {}":               false,
		"while (node = node.parent) {}": false,
		"while (a = 1) {}":              true,
		"while (a = b.c) {}":            false,
		"for (; a = 1; ) {}":            true,
		// A ternary condition needs one pair of parentheses to hold an assignment; a second pair marks it as intended.
		"const x = (a = 1) ? 1 : 2;":    true,
		"const x = ((a = 1)) ? 1 : 2;":  false,
		"if (a == 1) {}":                false,
		"if ((a, b) = 1) {}":            false,
		"do {} while (a = 'text');":     true,
		"if (a = -1) {}":                true,
		"if (this.a = b) {}":            true,
		"if (a[0] = 'x') {}":            true,
		"if (a = b?.c) {}":              true,
		"while (items = items.next) {}": false,
		"while (items = other.next) {}": false,
		"if (items = items.next) {}":    false,
		"if (items = other.next) {}":    true,
		"if (a = true) {}":              true,
		"if (a = null) {}":              true,
		"if (a = `template`) {}":        true,
		"if (a = 1n) {}":                false,
		"if (a = /re/) {}":              false,
		"if (a = [1]) {}":               false,
		"if (a = { b: 1 }) {}":          false,
		"if (a = new B()) {}":           false,
		"if (a = (b)) {}":               false,
		"if (a += 1) {}":                false,
	}
	for source, want := range cases {
		file := parseSource(source)
		reported := false
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if assignmentInCondition(node) != nil {
				reported = true
			}
		})
		if reported != want {
			t.Errorf("%q: reported = %v, want %v", source, reported, want)
		}
	}
}

func TestInvalidTypeofLiteralInBothOrdersAndSwitchCases(t *testing.T) {
	cases := map[string]string{
		"typeof x === 'strng'":                        "strng",
		"'strng' == typeof x":                         "strng",
		"typeof x === 'string'":                       "",
		"typeof (x) !== ('nul')":                      "nul",
		"typeof x === y":                              "",
		"x === 'strng'":                               "",
		"switch (typeof x) { case 'numbr': break; }":  "numbr",
		"switch (typeof x) { case 'number': break; }": "",
		"switch (x) { case 'numbr': break; }":         "",
		"typeof x === `fucntion`":                     "fucntion",
	}
	for source, want := range cases {
		file := parseSource(source)
		got := ""
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if literal := invalidTypeofLiteral(node); literal != nil && got == "" {
				got = literal.Text()
			}
		})
		if got != want {
			t.Errorf("%q: literal = %q, want %q", source, got, want)
		}
	}
}

func TestLoopHelpersReadTheLoopHeader(t *testing.T) {
	file := parseSource(`
for (let i = 0; i <= items.length; i++) {}
for (let i = 1; i <= items.length; i++) {}
for (let i = 0, j = 0; i <= items.length; i++) {}
for (var k = 0; k <= this.items.length; k += 1) {}
for (i = 0; i <= items.length; i++) {}
`)
	loops := nodesOfKind(file, ast.KindForStatement)
	names := []string{}
	for _, loop := range loops {
		names = append(names, loopIndexName(loop))
	}
	want := []string{"i", "", "", "k", ""}
	for index := range want {
		if names[index] != want[index] {
			t.Errorf("loop %d: index name %q, want %q", index, names[index], want[index])
		}
	}
	for index, loop := range loops {
		if want[index] == "" {
			continue
		}
		if !stepsByOne(loop.AsForStatement().Incrementor, want[index]) {
			t.Errorf("loop %d: stepsByOne = false, want true", index)
		}
	}
	if stepsByOne(loops[0].AsForStatement().Incrementor, "j") {
		t.Error("an incrementor of another variable does not step the index")
	}
	if stepsByOne(nil, "i") {
		t.Error("a missing incrementor does not step")
	}
}

func TestPlainReceiverTextAcceptsNamesAndPropertyChainsOnly(t *testing.T) {
	cases := map[string]string{
		"items":               "items",
		"this":                "this",
		"this.items":          "this.items",
		"a.b.c":               "a.b.c",
		"a.b().c":             "",
		"a[0]":                "",
		"a.b!.c":              "",
		"(a)":                 "",
		"a?.b":                "a?.b",
		"new A().items":       "",
		"items.length":        "items.length",
		"this.items.length":   "this.items.length",
		"a . b":               "a . b",
		"a\n  .b":             "a\n  .b",
		"a /* c */ .b":        "a /* c */ .b",
		"[1, 2].length":       "",
		"cache.get(key).list": "",
	}
	for source, want := range cases {
		file := parseSource(source + ";")
		context := rule.NewContext(nil, nil, file, "reliability")
		expression := file.Statements.Nodes[0].Expression()
		got, ok := plainReceiverText(context, expression)
		if want == "" && ok {
			t.Errorf("%q: got %q, want no receiver", source, got)
		}
		if want != "" && (!ok || got != want) {
			t.Errorf("%q: got (%q, %v), want %q", source, got, ok, want)
		}
	}
}

func TestPlainAssignmentsLooksThroughBlocksAndIfs(t *testing.T) {
	cases := []struct {
		body string
		want []string
		ok   bool
	}{
		{"a = 1;", []string{"a"}, true},
		{"a = 1; b = 2;", []string{"a", "b"}, true},
		{"{ a = 1; } if (x) b = 2;", []string{"a", "b"}, true},
		{"if (x) a = 1; else b = 2;", nil, false},
		{"a.b = 1;", nil, false},
		{"a += 1;", nil, false},
		{"f();", nil, false},
		{"", []string{}, true},
		{"if (x) { if (y) { c = 3; } }", []string{"c"}, true},
	}
	for _, testCase := range cases {
		file := parseSource("try { " + testCase.body + " } catch {}")
		tryBlock := nodesOfKind(file, ast.KindTryStatement)[0].AsTryStatement().TryBlock
		got, ok := plainAssignments(tsx.Statements(tryBlock))
		if ok != testCase.ok || len(got) != len(testCase.want) {
			t.Errorf("%q: got (%v, %v), want (%v, %v)", testCase.body, got, ok, testCase.want, testCase.ok)
			continue
		}
		for index := range got {
			if got[index] != testCase.want[index] {
				t.Errorf("%q: got %v, want %v", testCase.body, got, testCase.want)
			}
		}
	}
}

func TestIsEmptyTypeNodeUnwrapsPromiseOnlyWhenAsked(t *testing.T) {
	cases := []struct {
		declaration   string
		unwrapPromise bool
		want          bool
	}{
		{"undefined", false, true},
		{"void", false, true},
		{"string | undefined", false, true},
		{"(string | void)", false, true},
		{"string", false, false},
		{"Promise<undefined>", false, false},
		{"Promise<undefined>", true, true},
		{"Promise<string | void>", true, true},
		{"Promise<string>", true, false},
		{"Promise<string, number>", true, false},
		{"Array<undefined>", true, false},
	}
	for _, testCase := range cases {
		file := parseSource("let value: " + testCase.declaration + ";")
		typeNode := nodesOfKind(file, ast.KindVariableDeclaration)[0].Type()
		if got := isEmptyTypeNode(typeNode, testCase.unwrapPromise); got != testCase.want {
			t.Errorf("%q (unwrap %v): got %v, want %v", testCase.declaration, testCase.unwrapPromise, got, testCase.want)
		}
	}
}

func TestSwallowKindNamesAndAbsentReason(t *testing.T) {
	if string(swallowEmpty) != "empty" || string(swallowLogs) != "logs" {
		t.Error("swallow kind names changed")
	}
	if reasonValue("") != rule.Undefined || reasonValue("why") != "why" {
		t.Error("an absent reason must be the explicit undefined")
	}
}

func TestIsLoggerReceiver(t *testing.T) {
	cases := []struct {
		names []string
		want  bool
	}{
		{nil, false},
		{[]string{"console", "log"}, true},
		{[]string{"logger", "info"}, true},
		{[]string{"this", "logger", "warn"}, true},
		{[]string{"this", "_log", "warn"}, true},
		{[]string{"this", "loggers", "warn"}, false},
		{[]string{"this"}, false},
		{[]string{"other", "log"}, false},
	}
	for _, testCase := range cases {
		if got := isLoggerReceiver(testCase.names); got != testCase.want {
			t.Errorf("isLoggerReceiver(%v) = %v, want %v", testCase.names, got, testCase.want)
		}
	}
}

func TestAbsenceTestingOperators(t *testing.T) {
	for kind, want := range map[ast.Kind]bool{
		ast.KindQuestionQuestionToken:       true,
		ast.KindBarBarToken:                 true,
		ast.KindAmpersandAmpersandToken:     true,
		ast.KindEqualsEqualsEqualsToken:     false,
		ast.KindPlusToken:                   false,
		ast.KindQuestionQuestionEqualsToken: false,
	} {
		if got := isAbsenceTestingOperator(kind); got != want {
			t.Errorf("isAbsenceTestingOperator(%v) = %v, want %v", kind, got, want)
		}
	}
}
