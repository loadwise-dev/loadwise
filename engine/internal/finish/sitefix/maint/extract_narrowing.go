package maint

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// referencePath is `a.b?.c!` and `a["b"]` as the path TypeScript narrows; false for anything else.
func referencePath(node *ast.Node) (string, bool) {
	switch node.Kind {
	case ast.KindIdentifier:
		return node.Text(), true
	case ast.KindThisKeyword:
		return "this", true
	case ast.KindParenthesizedExpression, ast.KindNonNullExpression:
		return referencePath(tsx.Unreparse(node.Expression()))
	case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
	default:
		return "", false
	}
	owner, ok := referencePath(tsx.Unreparse(node.Expression()))
	if !ok {
		return "", false
	}
	if node.Kind == ast.KindPropertyAccessExpression {
		if ast.IsIdentifier(node.Name()) {
			return owner + "." + node.Name().Text(), true
		}
		return "", false
	}
	argument := node.AsElementAccessExpression().ArgumentExpression
	if ast.IsStringLiteralLike(argument) {
		return owner + "." + argument.Text(), true
	}
	if ast.IsIdentifier(argument) {
		return owner + "[" + argument.Text() + "]", true
	}
	return "", false
}

func isPathNode(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindIdentifier, ast.KindThisKeyword, ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
		return true
	}
	return false
}

// addPaths adds the paths under root; a called function is not narrowed by the call.
func addPaths(root *ast.Node, paths map[string]bool) {
	walkDescendants(root, func(node *ast.Node) {
		owner := parent(node)
		callee := owner != nil && owner.Kind == ast.KindCallExpression && tsx.Unreparse(owner.Expression()) == node
		if isPathNode(node) && !callee {
			if found, ok := referencePath(node); ok {
				paths[found] = true
			}
		}
	})
}

var assertName = regexp.MustCompile(`(?i)^assert`)

// narrowingParts are the expressions whose paths TypeScript may narrow for the code after them.
func narrowingParts(node *ast.Node) []*ast.Node {
	switch node.Kind {
	case ast.KindIfStatement, ast.KindWhileStatement, ast.KindDoStatement, ast.KindSwitchStatement:
		return []*ast.Node{tsx.Unreparse(node.Expression())}
	case ast.KindForStatement:
		return []*ast.Node{node.AsForStatement().Condition}
	case ast.KindConditionalExpression:
		return []*ast.Node{node.AsConditionalExpression().Condition}
	case ast.KindBinaryExpression:
		binary := node.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if ast.IsAssignmentOperator(operator) || operator == ast.KindAmpersandAmpersandToken ||
			operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken {
			return []*ast.Node{binary.Left}
		}
	case ast.KindCallExpression:
		path, _ := referencePath(tsx.Unreparse(node.Expression()))
		parts := strings.Split(path, ".")
		if assertName.MatchString(parts[len(parts)-1]) {
			return node.Arguments()
		}
	case ast.KindPrefixUnaryExpression, ast.KindPostfixUnaryExpression:
		if isIncrement(node) {
			return []*ast.Node{incrementOperand(node)}
		}
	case ast.KindVariableDeclaration, ast.KindParameter:
		// A declared union narrows to the type of its initializer.
		if node.Initializer() != nil {
			return []*ast.Node{node.Name()}
		}
	}
	return nil
}

// narrowedPaths are the paths of fn outside the statement that a condition, assertion or assignment may narrow.
func narrowedPaths(fn *ast.Node, statement *ast.Node) map[string]bool {
	paths := map[string]bool{}
	var walk func(node *ast.Node)
	walk = func(node *ast.Node) {
		if node == statement {
			return
		}
		for _, part := range narrowingParts(node) {
			if part != nil {
				addPaths(part, paths)
			}
		}
		forEachChild(node, walk)
	}
	walk(fn)
	return paths
}

// plainType is a type narrowing cannot change: known, and neither a union nor any/unknown.
func plainType(t *checker.Type) bool {
	return t.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsNever) == 0 && !t.IsUnion()
}

func constantSymbol(symbol *ast.Symbol) bool {
	declaration := declarationOfSymbol(symbol)
	if declaration == nil {
		return false
	}
	if ast.IsVariableDeclaration(declaration) || declaration.Kind == ast.KindBindingElement {
		list := bindingList(declaration)
		return list != nil && list.Kind == ast.KindVariableDeclarationList && list.LoadFlags()&ast.NodeFlagsConst != 0
	}
	switch declaration.Kind {
	case ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport, ast.KindClassDeclaration, ast.KindEnumDeclaration:
		return true
	}
	return false
}

// narrowingLost: a path the statement reads is narrowed outside it, and a separate function would see only its
// declared type.
func narrowingLost(statement *ast.Node, fn *ast.Node, typeChecker *checker.Checker, variables []*freeVariable, builtDeclaration *ast.Node) bool {
	narrowed := narrowedPaths(fn, statement)
	parameters := map[*ast.Symbol]bool{}
	for _, variable := range variables {
		parameters[variable.symbol] = true
	}
	lost := false
	var walk func(node *ast.Node)
	walk = func(node *ast.Node) {
		if lost {
			return
		}
		path, ok := "", false
		if isPathNode(node) {
			path, ok = referencePath(node)
		}
		owner := parent(node)
		if ok && narrowed[path] && !(owner != nil && owner.Kind == ast.KindPropertyAccessExpression && owner.Name() == node) {
			if ast.IsIdentifier(node) {
				symbol := symbolOf(typeChecker, node)
				declaration := declarationOfSymbol(symbol)
				switch {
				case symbol == nil:
					lost = true
				case parameters[symbol]:
					// The parameter type is read at this spot, so it is narrowed already, unless it is unknown here.
					lost = typeChecker.GetTypeAtLocation(node).Flags()&checker.TypeFlagsAny != 0
				case declaration != nil && (contains(statement, declaration) || declaration == builtDeclaration):
					lost = false
				default:
					lost = !(plainType(typeChecker.GetTypeOfSymbol(symbol)) ||
						(declaration != nil && constantSymbol(symbol) && !ast.IsVariableDeclaration(declaration) &&
							declaration.Kind != ast.KindBindingElement))
				}
			} else if strings.Contains(path, ".") || strings.Contains(path, "[") {
				var property *ast.Symbol
				if node.Kind == ast.KindPropertyAccessExpression {
					property = typeChecker.GetSymbolAtLocation(node.Name())
				}
				if property == nil || !plainType(typeChecker.GetTypeOfSymbol(property)) {
					lost = true
				}
			}
		}
		forEachChild(node, walk)
	}
	walk(statement)
	return lost
}
