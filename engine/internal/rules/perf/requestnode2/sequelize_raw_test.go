package requestnode2

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func ormReadExpression(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/read.ts", Path: "/read.ts"}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression()
}

func TestLeanOptionPrecedence(t *testing.T) {
	for _, test := range []struct {
		options            string
		enabled, overrides bool
	}{
		{"{}", false, false},
		{"{ lean: true, ...{ sort: 1 } }", true, true},
		{"{ lean: true, ...{ lean: false } }", false, true},
		{"{ lean: true, [key]: 1 }", false, true},
		{"{ [key]: 1, ['lean']: {} }", true, true},
		{"{ lean: true, lean: 1 }", false, true},
		{"{ Lean: true }", false, false},
		{"{ 'le\\u0061n': true }", true, true},
	} {
		expression := ormReadExpression("(" + test.options + ")")
		mode := readLeanOption(expression, nil, 0)
		enabled, overrides := mode == leanEnabled, mode != leanUnspecified
		if enabled != test.enabled || overrides != test.overrides {
			t.Errorf("readLeanOption(%q) = (%v,%v), want (%v,%v)", test.options, enabled, overrides, test.enabled, test.overrides)
		}
	}
}

func TestMongooseQueryChain(t *testing.T) {
	for _, test := range []struct {
		source string
		lean   bool
	}{
		{"Model.find({}, {lean:true})", false},
		{"Model.find({}, {}, {lean:true}).setOptions({limit:2}).exec()", true},
		{"Model.find().lean().sort().setOptions({lean:false})", false},
		{"Model.find().lean(false).lean().exec()", true},
		{"(Model.find().lean()).lean(false)", false},
		{"(Model.find().lean(false)).lean()", true},
	} {
		expression := ormReadExpression(test.source)
		var readCall *ast.Node
		var visit func(*ast.Node)
		visit = func(node *ast.Node) {
			if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "find" {
				readCall = node
			}
			tsx.ForEachChild(node, visit)
		}
		visit(expression)
		outer, lean := unwrapQueryChain(readCall, nil, true)
		if outer != expression || lean != test.lean {
			t.Errorf("unwrapQueryChain(%q) outer correct = %v, lean = %v, want %v", test.source, outer == expression, lean, test.lean)
		}
	}
}

func TestSequelizeShapeOptions(t *testing.T) {
	for _, test := range []struct {
		options string
		lacks   bool
	}{
		{"{ where: {}, ...{ order: [] } }", true},
		{"{ ...{ include: [] }, raw: false }", false},
		{"{ ['plain']: false }", false},
		{"{ [key]: false }", false},
		{"{ RAW: true }", true},
	} {
		if got := lacksShapeOptions(ormReadExpression("("+test.options+")"), nil, 0); got != test.lacks {
			t.Errorf("lacksShapeOptions(%q) = %v, want %v", test.options, got, test.lacks)
		}
	}
	for _, depth := range []int{7, 8} {
		expression := ormReadExpression("(" + strings.Repeat("{...", depth) + "{lean:true}" + strings.Repeat("}", depth) + ")")
		mode := readLeanOption(expression, nil, 0)
		enabled, overrides := mode == leanEnabled, mode != leanUnspecified
		if !overrides || enabled != (depth < 8) || lacksShapeOptions(expression, nil, 0) != (depth < 8) {
			t.Errorf("Unexpected spread depth limit at %d", depth)
		}
	}
}

func TestSequelizeDefaultID(t *testing.T) {
	for _, test := range []struct {
		source string
		hasID  bool
	}{
		{"db.define('A', {name:'text'})", true},
		{"db.define('A', {name:{primaryKey:true}})", false},
		{"db.define('A', {name:{primaryKey:true,primaryKey:false}})", true},
		{"db.define('A', {}, {noPrimaryKey:true})", false},
		{"db.define('A', {id:'number'}, {noPrimaryKey:true})", true},
	} {
		if got := isDeclaredAttribute(ormReadExpression(test.source), defineAttributesIndex, "id", nil); got != test.hasID {
			t.Errorf("isDeclaredAttribute(%q, id) = %v, want %v", test.source, got, test.hasID)
		}
	}
}
