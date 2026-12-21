package tsx

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func parseForTest(name string, text string) *ast.SourceFile {
	options := ast.SourceFileParseOptions{FileName: name, Path: tspath.ToPath(name, "/", false)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(name))
}

func collectNodes(file *ast.SourceFile) []*ast.Node {
	var nodes []*ast.Node
	ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		nodes = append(nodes, node)
	})
	return nodes
}

// A JSDoc cast in a JavaScript file is synthesized as a cast node, which TypeScript's tree does not have: the walks
// skip it and visit its expression in its place, and Parent and Unreparse look through it.
func TestIsReparsedCastOnJSDocCastInJavaScript(t *testing.T) {
	file := parseForTest("/project/cast.js", "const value = unknown();\nconst text = /** @type {string} */ (value);\n")
	var parenthesized *ast.Node
	for _, node := range collectNodes(file) {
		if IsReparsedCast(node) || node.Kind == ast.KindAsExpression || IsReparsed(node) {
			t.Fatalf("the walk visited a synthesized node of kind %v", node.Kind)
		}
		if node.Kind == ast.KindParenthesizedExpression {
			parenthesized = node
		}
	}
	if parenthesized == nil {
		t.Fatalf("the walk should visit the parenthesized expression")
	}
	cast := parenthesized.Expression()
	if !IsReparsedCast(cast) {
		t.Fatalf("the parenthesized expression should hold the synthesized cast, got %v", cast.Kind)
	}
	// typescript-go leaves the cast node itself unflagged and flags its cloned type.
	if IsReparsed(cast) || !IsReparsed(cast.Type()) {
		t.Fatalf("expected an unflagged cast with a reparsed type")
	}
	var children []*ast.Node
	ForEachChild(parenthesized, func(child *ast.Node) { children = append(children, child) })
	if len(children) != 1 || children[0].Kind != ast.KindIdentifier || Text(file, children[0]) != "value" {
		t.Fatalf("ForEachChild of the parenthesized expression should give the identifier `value` alone, got %v", children)
	}
	inner := Unreparse(cast)
	if inner == nil || IsReparsedCast(inner) || inner.Kind != ast.KindIdentifier || Text(file, inner) != "value" {
		t.Fatalf("Unreparse of the cast should give the identifier `value`, got %v", inner)
	}
	if parent := Parent(inner); parent == nil || parent.Kind != ast.KindParenthesizedExpression {
		t.Fatalf("Parent of the identifier should skip the cast and give the parenthesized expression, got %v", parent)
	}
}

// The same source as TypeScript has no synthesized node: a real `as` expression is not a reparsed cast.
func TestIsReparsedCastIgnoresRealCasts(t *testing.T) {
	file := parseForTest("/project/cast.ts", "const value: unknown = 1;\nconst text = value as string;\n")
	sawAs := false
	for _, node := range collectNodes(file) {
		if node.Kind == ast.KindAsExpression {
			sawAs = true
		}
		if IsReparsedCast(node) {
			t.Fatalf("a TypeScript file holds no synthesized cast, got %v", node.Kind)
		}
	}
	if !sawAs {
		t.Fatalf("the source has an as expression")
	}
}

// ts.skipParentheses reaches the expression of a JSDoc cast: the cast typescript-go synthesizes is not in its tree.
func TestSkipParenthesesPassesJSDocCasts(t *testing.T) {
	for _, source := range []string{
		"const text = /** @type {string} */ (value);\n",
		"const text = (/** @type {string} */ ((value)));\n",
		"const text = /** @satisfies {string} */ (value);\n",
	} {
		file := parseForTest("/project/cast.js", source)
		declaration := file.Statements.Nodes[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
		skipped := SkipParentheses(declaration.Initializer())
		if skipped.Kind != ast.KindIdentifier || Text(file, skipped) != "value" {
			t.Errorf("SkipParentheses of %q gave kind %v, want the identifier `value`", source, skipped.Kind)
		}
	}
}
