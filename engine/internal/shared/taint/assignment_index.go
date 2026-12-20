// Port of lib/security/taint/assignment-index.ts.
// Indexes of the writes to a variable and to its fields inside a scope, shared by the guard and
// provenance analyses so each scope is walked once per checker.
package taint

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// valueAssignmentOperators are the writes that can store the right-hand value in the variable.
func isValueAssignmentOperator(kind ast.Kind) bool {
	switch kind {
	case ast.KindEqualsToken,
		ast.KindPlusEqualsToken,
		ast.KindBarBarEqualsToken,
		ast.KindQuestionQuestionEqualsToken,
		ast.KindAmpersandAmpersandEqualsToken:
		return true
	}
	return false
}

// assignmentIndexes is assignmentIndexes of the TS: checker -> scope -> declaration -> writes.
var assignmentIndexes = rule.NewKey[map[*ast.Node]map[*ast.Node][]*ast.Node]("taint.assignmentIndexes")

// skipOuterExpressions is ts.skipOuterExpressions(node) with its default kinds.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// writtenDeclaration is `symbol?.valueDeclaration ?? symbol?.declarations?.[0]`.
func writtenDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// AssignmentsTo is the `=`, `+=`, `||=`, `??=` and `&&=` writes to `declaration` inside `scope`, in source order. The
// writes of a scope are indexed once per checker, so resolving each `let` of a long function or
// module does not walk the whole scope again.
func AssignmentsTo(declaration *ast.Node, scope *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	byScope := assignmentIndexes.InChecker(typeChecker, func() map[*ast.Node]map[*ast.Node][]*ast.Node {
		return map[*ast.Node]map[*ast.Node][]*ast.Node{}
	})
	byDeclaration, indexed := byScope[scope]
	if !indexed {
		writes := map[*ast.Node][]*ast.Node{}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if ast.IsBinaryExpression(node) {
				binary := node.AsBinaryExpression()
				if isValueAssignmentOperator(binary.OperatorToken.Kind) && ast.IsIdentifier(binary.Left) {
					written := writtenDeclaration(typeChecker.GetSymbolAtLocation(binary.Left))
					if written != nil {
						writes[written] = append(writes[written], node)
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(scope)
		byDeclaration = writes
		byScope[scope] = byDeclaration
	}
	return byDeclaration[declaration]
}

// FieldWrite is a write to one field of an object binding; a nil path entry is a computed key (`name` is undefined
// for a computed key).
type FieldWrite struct {
	Path       []*string
	Assignment *ast.Node
}

// fieldWriteIndexes is fieldWriteIndexes of the TS: checker -> scope -> declaration -> field writes.
var fieldWriteIndexes = rule.NewKey[map[*ast.Node]map[*ast.Node][]FieldWrite]("taint.fieldWriteIndexes")

func writtenFieldName(target *ast.Node) *string {
	if ast.IsPropertyAccessExpression(target) {
		name := target.Name().Text()
		return &name
	}
	if !ast.IsElementAccessExpression(target) {
		return nil
	}
	key := skipOuterExpressions(target.AsElementAccessExpression().ArgumentExpression)
	if ast.IsStringLiteralLike(key) || ast.IsNumericLiteral(key) {
		text := key.Text()
		return &text
	}
	return nil
}

// FieldWritesTo is the `object.field = value` and `object['field'] = value` writes (also `+=`, `||=`, `??=`, `&&=`)
// to fields of `declaration` inside `scope`, in source order. `const` pins only the binding, so a
// literal initializer is not the whole value once a field is written. Indexed once per scope, as
// `assignmentsTo` is.
func FieldWritesTo(declaration *ast.Node, scope *ast.Node, typeChecker *checker.Checker) []FieldWrite {
	byScope := fieldWriteIndexes.InChecker(typeChecker, func() map[*ast.Node]map[*ast.Node][]FieldWrite {
		return map[*ast.Node]map[*ast.Node][]FieldWrite{}
	})
	byDeclaration, indexed := byScope[scope]
	if !indexed {
		writes := map[*ast.Node][]FieldWrite{}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if ast.IsBinaryExpression(node) {
				binary := node.AsBinaryExpression()
				if isValueAssignmentOperator(binary.OperatorToken.Kind) &&
					(ast.IsPropertyAccessExpression(binary.Left) || ast.IsElementAccessExpression(binary.Left)) {
					path := []*string{writtenFieldName(binary.Left)}
					object := skipOuterExpressions(binary.Left.Expression())
					for ast.IsPropertyAccessExpression(object) || ast.IsElementAccessExpression(object) {
						path = append([]*string{writtenFieldName(object)}, path...)
						object = skipOuterExpressions(object.Expression())
					}
					var symbol *ast.Symbol
					if ast.IsIdentifier(object) {
						symbol = typeChecker.GetSymbolAtLocation(object)
					}
					written := writtenDeclaration(symbol)
					if written != nil {
						writes[written] = append(writes[written], FieldWrite{Path: path, Assignment: node})
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(scope)
		byDeclaration = writes
		byScope[scope] = byDeclaration
	}
	return byDeclaration[declaration]
}

// AlwaysOverwrites: a plain `=` statement in the declaration's own block runs whenever the declaration does. A write
// inside an `if`, a loop or a callback, or a `||=`, may not run, so the field keeps its earlier value.
func AlwaysOverwrites(assignment *ast.Node, declaration *ast.Node) bool {
	parent := tsx.Parent(assignment)
	return assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		ast.IsExpressionStatement(parent) &&
		parent.Parent == declaration.Parent.Parent.Parent
}

// StableDeclarationKind is a parameter, a `const`, a `let` with an initializer, or a name destructured from one: 'fixed', or
// 'let' when it is stable only if no write other than its initializer exists; "" is the TS undefined.
// A `var` initializer inside a loop rewrites the one function-wide binding, so `var` stays out.
func StableDeclarationKind(declaration *ast.Node) string {
	current := declaration
	for ast.IsBindingElement(current) {
		current = current.Parent.Parent
	}
	if ast.IsParameterDeclaration(current) {
		return "fixed"
	}
	if !ast.IsVariableDeclaration(current) {
		return ""
	}
	if coresyntaxast.HasBitFlag(current.Parent.Flags, ast.NodeFlagsConst) {
		return "fixed"
	}
	if coresyntaxast.HasBitFlag(current.Parent.Flags, ast.NodeFlagsLet) && current.Initializer() != nil {
		return "let"
	}
	return ""
}
