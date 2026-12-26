package collectionscollection

import (
	"math"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func projectionExpression(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/projection.ts", Path: "/projection.ts"}, "("+source+");", core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression().Expression()
}

func TestLiteralWidth(t *testing.T) {
	for _, test := range []struct {
		source string
		depth  int
		want   float64
	}{
		{"{}", 0, 0},
		{"{a, b: 1, ...(include && {c, ...{d: 2}})}", 0, 4},
		{"{a, a: 2}", 0, 2},
		{"{[name]: 1}", 0, math.Inf(1)},
		{"{...unknown}", 0, math.Inf(1)},
		{"{a}", collections.MaxBoundDepth, 1},
		{"{...{a}}", collections.MaxBoundDepth, math.Inf(1)},
	} {
		if got := literalWidth(projectionExpression(test.source), test.depth); got != test.want {
			t.Errorf("literalWidth(%q, %d) = %v, want %v", test.source, test.depth, got, test.want)
		}
	}
}

func TestProjectionRequiresString(t *testing.T) {
	value, accumulator := projectionExpression("item"), projectionExpression("acc")
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"typeof item === 'string' && item ? next : acc", true},
		{"item && typeof item === 'string' ? next : acc", false},
		{"typeof item === 'String' ? next : acc", false},
		{"typeof item === 'string' ? next : another", false},
	} {
		if got := requiresString(projectionExpression(test.source), value, accumulator); got != test.want {
			t.Errorf("requiresString(%q) = %v", test.source, got)
		}
	}
}

func TestProjectionFieldUse(t *testing.T) {
	for _, test := range []struct {
		source, key    string
		assignment, ok bool
	}{
		{"options.flags = true", "flags", true, true},
		{"options.flags = true", "other", false, true},
		{"options.flags", "flags", false, false},
		{"options.flags", "", false, true},
		{"options.__proto__ = true", "", false, false},
		{"options.flags()", "", false, false},
		{"options[flag]", "", false, false},
	} {
		access := projectionExpression(test.source)
		if ast.IsBinaryExpression(access) {
			access = access.AsBinaryExpression().Left
		}
		if ast.IsCallExpression(access) {
			access = access.Expression()
		}
		value, ok := checkedFieldUse(access.Expression(), test.key)
		if (value != nil) != test.assignment || ok != test.ok {
			t.Errorf("checkedFieldUse(%q, %q) returned assignment=%v ok=%v", test.source, test.key, value != nil, ok)
		}
	}
}

func TestProjectionMetadataOwner(t *testing.T) {
	for _, test := range []struct {
		name string
		want bool
	}{
		{"MetadataColumn", true}, {"Metadatafield", false}, {"UserMetadata", true},
		{"UserEntityMaps", true}, {"UserEntityMap", false}, {"MetadataÉ", false}, {"ÜMetadata", false},
	} {
		if got := metadataOwnerPattern.Test(test.name); got != test.want {
			t.Errorf("metadataOwnerPattern.Test(%q) = %v", test.name, got)
		}
	}
}

func TestProjectionFieldReadDepth(t *testing.T) {
	expression := projectionExpression("serialize(normalize(source[key]))")
	if got := fieldRead(expression, nil, collections.MaxBoundDepth-3); got == nil || !ast.IsElementAccessExpression(got) {
		t.Error("expected the nested field read before the depth limit")
	}
	if got := fieldRead(expression, nil, collections.MaxBoundDepth-2); got != nil {
		t.Error("expected no field read at the depth limit")
	}
}

func TestProjectionSelectsKeys(t *testing.T) {
	for _, test := range []struct {
		source string
		depth  int
		want   bool
	}{
		{"keyof T", collections.MaxBoundDepth - 1, true},
		{"Extract<keyof T, string>", collections.MaxBoundDepth - 2, true},
		{"Extract<keyof T, string>", collections.MaxBoundDepth - 1, false},
		{"Extract<string, keyof T>", 0, false},
		{"readonly string[]", 0, false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/projection.ts", Path: "/projection.ts"}, "type Fields = "+test.source+";", core.ScriptKindTS)
		if got := selectsKeys(file.Statements.Nodes[0].Type(), nil, test.depth); got != test.want {
			t.Errorf("selectsKeys(%q, depth %d) = %v", test.source, test.depth, got)
		}
	}
}
