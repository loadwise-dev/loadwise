package taintpath

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Whether a guarded value, or a path inside it, is written again between its guard and its use.

// isAssignmentOperatorKind is `kind >= FirstAssignment && kind <= LastAssignment`.
func isAssignmentOperatorKind(kind ast.Kind) bool {
	return kind >= ast.KindFirstAssignment && kind <= ast.KindLastAssignment
}

// isIncrementOrDecrement is `operator === PlusPlusToken || operator === MinusMinusToken`.
func isIncrementOrDecrement(operator ast.Kind) bool {
	return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
}

// assignedSymbol is the symbol an assignment-target identifier writes: a shorthand property resolves to the variable.
func assignedSymbol(identifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if parent := identifier.Parent; ast.IsShorthandPropertyAssignment(parent) {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(identifier)
}

// IsReassigned is isReassigned; `before` limits the check to writes that already happened at that source position, so a
// later reassignment does not change what an earlier use denotes. before is nil when the TS argument is omitted.
func IsReassigned(scope *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker, properties bool, before *int) bool {
	isSubject := func(node *ast.Node) bool {
		value := sharedmisc.UnwrapExpression(node)
		for properties && (ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value)) {
			value = sharedmisc.UnwrapExpression(value.Expression())
		}
		return ast.IsIdentifier(value) && typeChecker.GetSymbolAtLocation(value) == symbol
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if before != nil && node.Pos() >= *before {
			return false
		}
		if ast.IsIdentifier(node) && node.Text() == symbol.Name && ast.IsAssignmentTarget(node) {
			if assignedSymbol(node, typeChecker) == symbol {
				return true
			}
		}
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			if isAssignmentOperatorKind(binary.OperatorToken.Kind) && isSubject(binary.Left) {
				return true
			}
		}
		if ast.IsPrefixUnaryExpression(node) {
			prefix := node.AsPrefixUnaryExpression()
			if isIncrementOrDecrement(prefix.Operator) && isSubject(prefix.Operand) {
				return true
			}
		}
		if ast.IsPostfixUnaryExpression(node) {
			postfix := node.AsPostfixUnaryExpression()
			if isIncrementOrDecrement(postfix.Operator) && isSubject(postfix.Operand) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

func isPathPrefix(prefix []string, full []string) bool {
	return len(prefix) <= len(full) && slices.Equal(prefix, full[:len(prefix)])
}

// accessPathPrefixResult is the `{ root, path, hasDynamic }` accessPathPrefix returns.
type accessPathPrefixResult struct {
	root       *ast.Node
	path       []string
	hasDynamic bool
}

func accessPathPrefix(node *ast.Node) *accessPathPrefixResult {
	if staticPath := seccore.StaticAccessPath(node); staticPath != nil {
		return &accessPathPrefixResult{root: staticPath.Root, path: staticPath.Path}
	}
	current := sharedmisc.UnwrapExpression(node)
	// collected runs from the tip of the access toward the root; the TS unshifts, so it is reversed at the end.
	var collected []string
	hasDynamic := false
	for ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current) {
		if ast.IsPropertyAccessExpression(current) {
			collected = append(collected, current.Name().Text())
		} else {
			key := ast.SkipOuterExpressions(tsx.Unreparse(current.AsElementAccessExpression().ArgumentExpression), ast.OEKAll)
			if ast.IsStringLiteralLike(key) {
				collected = append(collected, key.Text())
			} else {
				collected = collected[:0]
				hasDynamic = true
			}
		}
		current = sharedmisc.UnwrapExpression(current.Expression())
	}
	if !ast.IsIdentifier(current) {
		return nil
	}
	slices.Reverse(collected)
	return &accessPathPrefixResult{root: current, path: collected, hasDynamic: hasDynamic}
}

func objectLiteralCopiesKey(source *ast.Node, key string) bool {
	value := sharedmisc.UnwrapExpression(source)
	if !ast.IsObjectLiteralExpression(value) {
		return true
	}
	return slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool {
		if ast.IsSpreadAssignment(property) {
			return true
		}
		name := property.Name()
		if name == nil || (!ast.IsIdentifier(name) && !ast.IsStringLiteralLike(name)) {
			return true
		}
		return name.Text() == key
	})
}

func isObjectAssignTarget(node *ast.Node, remainingForTarget func(expression *ast.Node) ([]string, bool)) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	arguments := callArguments(node)
	if len(arguments) < 2 {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "assign" {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(receiver) || receiver.Text() != "Object" {
		return false
	}
	remaining, ok := remainingForTarget(arguments[0])
	if !ok {
		return false
	}
	if len(remaining) == 0 {
		return true
	}
	targetKey := remaining[0]
	return slices.ContainsFunc(arguments[1:], func(argument *ast.Node) bool { return objectLiteralCopiesKey(argument, targetKey) })
}

// precedesCallback: a direct assignment in the declaring function before an inline callback is created
// precedes its local guard. A sibling function can run later regardless of source order.
func precedesCallback(node *ast.Node, scope *ast.Node, callback *ast.Node) bool {
	if callback == nil || node.End() > callback.Pos() || !(ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) {
		return false
	}
	statement := node.Parent
	return ast.IsExpressionStatement(statement) && ast.IsBlock(statement.Parent) && statement.Parent.Parent == scope
}

// pathRange is the `{ start, end }` range of isPathRewritten's options.
type pathRange struct {
	Start int
	End   int
}

// pathRewriteOptions is the `{ range, callback }` options object of isPathRewritten; a nil field is the omitted one.
type pathRewriteOptions struct {
	Range    *pathRange
	Callback *ast.Node
}

func isPathRewritten(scope *ast.Node, symbol *ast.Symbol, path []string, typeChecker *checker.Checker, options pathRewriteOptions) bool {
	rewriteRange, callback := options.Range, options.Callback
	if len(path) == 0 && rewriteRange == nil {
		return IsReassigned(scope, symbol, typeChecker, false, nil)
	}
	aliases := map[*ast.Symbol][]string{}
	var collectAliases func(node *ast.Node)
	collectAliases = func(node *ast.Node) {
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Initializer() != nil {
			rhs := seccore.StaticAccessPath(sharedmisc.UnwrapExpression(node.Initializer()))
			if rhs != nil &&
				len(rhs.Path) < len(path) &&
				typeChecker.GetSymbolAtLocation(rhs.Root) == symbol &&
				isPathPrefix(rhs.Path, path) {
				if aliasSymbol := typeChecker.GetSymbolAtLocation(node.Name()); aliasSymbol != nil {
					aliases[aliasSymbol] = path[len(rhs.Path):]
				}
			}
		}
		tsx.ForEachChild(node, collectAliases)
	}
	collectAliases(scope)

	remainingForTarget := func(expression *ast.Node) ([]string, bool) {
		access := accessPathPrefix(sharedmisc.UnwrapExpression(expression))
		if access == nil {
			return nil, false
		}
		rootSymbol := typeChecker.GetSymbolAtLocation(access.root)
		if rootSymbol == nil {
			return nil, false
		}
		targetPath := path
		if rootSymbol != symbol {
			aliased, found := aliases[rootSymbol]
			if !found {
				return nil, false
			}
			targetPath = aliased
		}
		if rootSymbol != symbol && len(access.path) == 0 && !access.hasDynamic {
			return nil, false
		}
		if access.hasDynamic {
			if len(access.path) < len(targetPath) && isPathPrefix(access.path, targetPath) {
				return []string{}, true
			}
			return nil, false
		}
		if isPathPrefix(access.path, targetPath) {
			return targetPath[len(access.path):], true
		}
		return nil, false
	}

	matchesGuardedPrefix := func(expression *ast.Node) bool {
		_, found := remainingForTarget(expression)
		return found && !precedesCallback(expression.Parent, scope, callback)
	}

	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if rewriteRange != nil && (node.End() <= rewriteRange.Start || node.Pos() >= rewriteRange.End) {
			return false
		}
		if rewriteRange != nil && (node.Pos() < rewriteRange.Start || node.End() > rewriteRange.End) {
			return tsx.ForEachChildUntil(node, visit)
		}
		if rewriteRange != nil &&
			(ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) &&
			ast.IsAssignmentTarget(node) &&
			matchesGuardedPrefix(node) {
			return true
		}
		if ast.IsIdentifier(node) && ast.IsAssignmentTarget(node) {
			if assignedSymbol(node, typeChecker) == symbol && !precedesCallback(node.Parent, scope, callback) {
				return true
			}
		}
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			if isAssignmentOperatorKind(binary.OperatorToken.Kind) && matchesGuardedPrefix(binary.Left) {
				return true
			}
		}
		if ast.IsPrefixUnaryExpression(node) {
			prefix := node.AsPrefixUnaryExpression()
			if isIncrementOrDecrement(prefix.Operator) && matchesGuardedPrefix(prefix.Operand) {
				return true
			}
		}
		if ast.IsPostfixUnaryExpression(node) {
			postfix := node.AsPostfixUnaryExpression()
			if isIncrementOrDecrement(postfix.Operator) && matchesGuardedPrefix(postfix.Operand) {
				return true
			}
		}
		if len(path) > 0 && isObjectAssignTarget(node, remainingForTarget) && !precedesCallback(node, scope, callback) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}
