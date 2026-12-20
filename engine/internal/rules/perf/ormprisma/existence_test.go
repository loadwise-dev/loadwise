package ormprisma

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseExistenceExpression(source string) *ast.Node {
	const name = "/existence.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
	return tsx.Statements(file.AsNode())[0].Expression()
}

func TestExistenceComparisons(t *testing.T) {
	for _, test := range []struct {
		source      string
		count       comparisonResult
		replacement string
	}{
		{"amount > (0)", present, "some()"},
		{"(0) < amount", present, "some()"},
		{"1 <= amount", present, "some()"},
		{"1 > amount", absent, "!some()"},
		{"amount < 1.0", absent, "!some()"},
		{"0 >= amount", absent, "!some()"},
		{"amount <= 0", absent, "!some()"},
		{"amount !== 0", present, "some()"},
		{"0 == amount", absent, "!some()"},
		{"amount === 1", "", ""},
		{"1 < amount", "", ""},
		{"amount > -1", "", ""},
		{"amount >= (1 as number)", "", "some()"},
		{"amount + 0", "", ""},
	} {
		binary := parseExistenceExpression(test.source).AsBinaryExpression()
		amount := binary.Left
		if !ast.IsIdentifier(amount) {
			amount = binary.Right
		}
		if got := countComparison(amount); got != test.count {
			t.Errorf("countComparison(%s) = %q, want %q", test.source, got, test.count)
		}
		if got := existenceComparison(amount, &rule.Context{}); got != test.replacement {
			t.Errorf("existenceComparison(%s) = %q, want %q", test.source, got, test.replacement)
		}
	}
}

func TestMikroManagerCountArguments(t *testing.T) {
	for _, test := range []struct {
		args string
		want []string
	}{
		{"", nil},
		{"Entity", []string{"Entity"}},
		{"...([Entity, filter] as const)", []string{"Entity", "filter"}},
		{"...[Entity], filter", []string{"Entity", "filter"}},
		{"Entity, ...[filter, options]", nil},
		{"Entity, filter, options", nil},
		{"...[Entity, ...filters]", nil},
		{"...[Entity, ,]", nil},
		{"...arguments", nil},
	} {
		call := parseExistenceExpression("count(" + test.args + ")")
		var names []string
		for _, argument := range mikroManagerCountArguments(tsx.Arguments(call)) {
			names = append(names, argument.Text())
		}
		if !slices.Equal(names, test.want) {
			t.Errorf("count(%s) arguments = %v, want %v", test.args, names, test.want)
		}
	}
}

func TestSimpleTest(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"active && (value !== null || !hidden)", true},
		{"(score as number) >= 1", true},
		{"(value ?? false)", true},
		{"value == 'x'", false},
		{"value++", false},
		{"visible || update()", false},
	} {
		if got := simpleTest(parseExistenceExpression(test.source), &rule.Context{}); got != test.want {
			t.Errorf("simpleTest(%s) = %v, want %v", test.source, got, test.want)
		}
	}
}
