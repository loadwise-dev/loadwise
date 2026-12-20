package collections

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parseSource(source string) *ast.SourceFile {
	const fileName = "/collections.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

// firstExpression is the expression of the first statement of the source.
func firstExpression(source string) *ast.Node {
	return parseSource(source).Statements.Nodes[0].Expression()
}

func TestIsFixedList(t *testing.T) {
	cases := map[string]bool{
		"[1, 2, 3]":                   true,
		"  ['a', \"b\", true, -1.5 ]": true,
		"[1, 2,]":                     true,
		"[1, , 2]":                    false,
		"[a, 1]":                      false,
		"[[1], 2]":                    false,
		"[1, 2":                       false,
		"['a,b', 'c']":                true,
		"['unclosed, 1]":              false,
		"[(1, 2)]":                    false,
		"{ length: 5 }":               true,
		"Array(3)":                    true,
		"new  Array (3)":              true,
		"Array.from({ length: n })":   true,
		"5":                           true,
		"5x":                          false,
		"items":                       false,
		"[]":                          true,
	}
	for expression, want := range cases {
		if got := IsFixedList(expression); got != want {
			t.Errorf("IsFixedList(%q) = %v; want %v", expression, got, want)
		}
	}
}

func TestSplitTopLevel(t *testing.T) {
	cases := []struct {
		text      string
		separator string
		want      []string
	}{
		{"a, b ,c", ",", []string{"a", "b", "c"}},
		{"", ",", []string{""}},
		{"f(a, b), [c, d], 'e,f'", ",", []string{"f(a, b)", "[c, d]", "'e,f'"}},
		{"a;b;;c", ";", []string{"a", "b", "", "c"}},
		{"(a, b", ",", nil},
		{"a, ]", ",", []string{"a", "]"}},
		{"'open", ",", nil},
		{"a\\, b", ",", []string{"a\\", "b"}},
		{"`t,${x}`, y", ",", []string{"`t,${x}`", "y"}},
		{"é, 😀, c", ",", []string{"é", "😀", "c"}},
	}
	for _, test := range cases {
		if got := SplitTopLevel(test.text, test.separator); !reflect.DeepEqual(got, test.want) {
			t.Errorf("SplitTopLevel(%q, %q) = %#v; want %#v", test.text, test.separator, got, test.want)
		}
	}
}

func TestClosingBracketCountsUTF16Units(t *testing.T) {
	cases := []struct {
		text string
		open int
		want int
	}{
		{"(a)", 0, 3},
		{"x(a(b))y", 1, 7},
		{"[')']", 0, 5},
		{"(]", 0, -1},
		{"(", 0, -1},
		{"{[}]}", 0, -1},
		// The emoji is two UTF-16 units, so the close sits one unit further than its rune index.
		{"(😀)", 0, 4},
		{"('\\')')", 0, 7},
	}
	for _, test := range cases {
		if got := ClosingBracket(test.text, test.open); got != test.want {
			t.Errorf("ClosingBracket(%q, %d) = %d; want %d", test.text, test.open, got, test.want)
		}
	}
}

func TestClosingQuote(t *testing.T) {
	cases := []struct {
		text string
		open int
		want int
	}{
		{"'abc'", 0, 5},
		{"'a\\'b'", 0, 6},
		{"\"abc", 0, -1},
		{"`a`b", 0, 3},
		{"x'😀'", 1, 5},
	}
	for _, test := range cases {
		if got := ClosingQuote(test.text, test.open); got != test.want {
			t.Errorf("ClosingQuote(%q, %d) = %d; want %d", test.text, test.open, got, test.want)
		}
	}
}

func TestIsUnusedAliasAndFormControl(t *testing.T) {
	if !IsUnusedAlias("_") || !IsUnusedAlias("_row") || IsUnusedAlias("row_") || IsUnusedAlias("") {
		t.Error("IsUnusedAlias does not follow startsWith('_')")
	}
	if !IsFormControl("input") || !IsFormControl("select") || !IsFormControl("textarea") || IsFormControl("button") || IsFormControl("INPUT") {
		t.Error("IsFormControl does not follow the TS set")
	}
}

func TestIsSafeInteger(t *testing.T) {
	cases := map[float64]bool{0: true, 3: true, -4: true, 1.5: false, 9007199254740991: true, 9007199254740992: false}
	for number, want := range cases {
		if got := isSafeInteger(number); got != want {
			t.Errorf("isSafeInteger(%v) = %v; want %v", number, got, want)
		}
	}
}

func TestAddBounds(t *testing.T) {
	if addBounds(2, 3) != 5 || addBounds(infinity, 1) != infinity || addBounds(1, infinity) != infinity {
		t.Error("addBounds does not let Infinity absorb a size")
	}
}

func TestIsDotSplitCall(t *testing.T) {
	cases := map[string]bool{
		"path.split('.')":    true,
		"path.split(`.`)":    true,
		"path.split(',')":    false,
		"path.split('.', 2)": false,
		"split('.')":         false,
		"path.join('.')":     false,
		"path":               false,
	}
	for source, want := range cases {
		if got := IsDotSplitCall(firstExpression(source)); got != want {
			t.Errorf("IsDotSplitCall(%q) = %v; want %v", source, got, want)
		}
	}
}

func TestIsConstAssertion(t *testing.T) {
	cases := map[string]bool{
		"[1] as const":     true,
		"([1] as const)":   true,
		"((1) as const)":   true,
		"[1] as number[]":  false,
		"[1] satisfies X":  false,
		"[1]":              false,
		"[1] as constants": false,
	}
	for source, want := range cases {
		if got := IsConstAssertion(firstExpression(source)); got != want {
			t.Errorf("IsConstAssertion(%q) = %v; want %v", source, got, want)
		}
	}
}

func TestHasSmallReadonlyTuple(t *testing.T) {
	cases := map[string]bool{
		"let x: readonly [1, 2, 3];":                   true,
		"let x: readonly [1, 2, 3, 4, 5, 6, 7, 8];":    true,
		"let x: readonly [1, 2, 3, 4, 5, 6, 7, 8, 9];": false,
		"let x: readonly [1, ...number[]];":            false,
		"let x: readonly [a: 1, ...b: number[]];":      false,
		"let x: readonly number[];":                    false,
		"let x: [1, 2];":                               false,
		"let x: readonly [a: 1, b?: 2];":               true,
	}
	for source, want := range cases {
		declaration := parseSource(source).Statements.Nodes[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
		if got := HasSmallReadonlyTuple(DeclaredTypeNode(declaration)); got != want {
			t.Errorf("HasSmallReadonlyTuple(%q) = %v; want %v", source, got, want)
		}
	}
	if HasSmallReadonlyTuple(nil) {
		t.Error("HasSmallReadonlyTuple(nil) must be false")
	}
}

func TestFallbackOperators(t *testing.T) {
	if !FallbackOperators.Has(ast.KindQuestionQuestionToken) || !FallbackOperators.Has(ast.KindBarBarToken) ||
		FallbackOperators.Has(ast.KindAmpersandAmpersandToken) {
		t.Error("FallbackOperators accepts only ?? and ||")
	}
}

func TestIsLiteralList(t *testing.T) {
	cases := []struct {
		source string
		limit  int
		want   bool
	}{
		{"['a', 1, true, false]", 4, true},
		{"['a', 1, true, false]", 3, false},
		{"[`a`]", 1, true},
		{"[`a${x}`]", 1, false},
		{"[null]", 1, false},
		{"[-1]", 1, false},
		{"[...a]", 1, false},
	}
	for _, test := range cases {
		if got := IsLiteralList(firstExpression(test.source), test.limit); got != test.want {
			t.Errorf("IsLiteralList(%q, %d) = %v; want %v", test.source, test.limit, got, test.want)
		}
	}
}

func TestBreakTargetsAndOutcomes(t *testing.T) {
	file := parseSource("outer: for (const a of b) { for (;;) { break; } switch (a) { case 1: break; } break outer; }")
	labeled := file.Statements.Nodes[0]
	outerLoop := labeled.AsLabeledStatement().Statement
	if !IsBreakTarget(outerLoop) || IsBreakTarget(outerLoop.AsForInOrOfStatement().Statement) {
		t.Fatal("IsBreakTarget: loops and switches are targets, blocks are not")
	}
	statements := outerLoop.AsForInOrOfStatement().Statement.AsBlock().Statements.Nodes
	innerBreak := statements[0].AsForStatement().Statement.AsBlock().Statements.Nodes[0]
	switchBreak := statements[1].AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes[0].AsCaseOrDefaultClause().Statements.Nodes[0]
	labelBreak := statements[2]
	if BreaksOutOf(innerBreak, outerLoop) || BreaksOutOf(switchBreak, outerLoop) {
		t.Error("a break whose target sits inside the owner does not leave the loop")
	}
	if !BreaksOutOf(labelBreak, outerLoop) {
		t.Error("a labeled break whose label is outside the owner leaves the loop")
	}
	if BreaksOutOf(labelBreak, labeled.Parent) {
		t.Error("a labeled break targeting a label inside the owner stays inside")
	}
}

func TestItemFailureFlow(t *testing.T) {
	cases := []struct {
		source string
		want   int
	}{
		{"{ log(); }", catchFallsThrough},
		{"{ throw e; }", catchThrows},
		{"{ return; }", catchExitsLoop},
		{"{ break; }", catchExitsLoop},
		{"{ continue; }", catchHandlesItem},
		{"{ if (a) { throw e; } }", catchThrows | catchFallsThrough},
		{"{ if (true) { throw e; } }", catchThrows},
		{"{ if (false) { throw e; } }", catchFallsThrough},
		{"{ if (a) throw e; else return; }", catchThrows | catchExitsLoop},
		{"{ try { throw e; } catch { log(); } }", catchFallsThrough},
		{"{ try { throw e; } catch { throw e; } }", catchThrows},
		{"{ try { log(); } finally { log(); } }", catchFallsThrough},
		{"{ try { throw e; } finally { return; } }", catchExitsLoop},
	}
	file := parseSource("for (const item of items) { }")
	owner := file.Statements.Nodes[0]
	for _, test := range cases {
		statement := parseSource(test.source).Statements.Nodes[0]
		if got := itemFailureFlow(statement, owner); got != test.want {
			t.Errorf("itemFailureFlow(%q) = %d; want %d", test.source, got, test.want)
		}
	}
}
