// Port of lib/reliability/signal-callables.ts.
// Which function body an updater expression hands to a setter — an inline arrow, a named function, or a method the
// class really calls — and whether that body hands the same reference back. A member a subclass can override, or
// that the class assigns over, is not that body.
package coreboundary

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// IsIncrementOrDecrement ports isIncrementOrDecrement.
func IsIncrementOrDecrement(node *ast.Node) bool {
	if ast.IsPrefixUnaryExpression(node) {
		operator := node.AsPrefixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(node) {
		operator := node.AsPostfixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	return false
}

// IsSignalUpdater ports isSignalUpdater.
func IsSignalUpdater(node *ast.Node) bool {
	return ast.IsArrowFunction(node) ||
		ast.IsFunctionExpression(node) ||
		ast.IsFunctionDeclaration(node) ||
		ast.IsMethodDeclaration(node)
}

// `this.append = (previous) => [...]`, `this['append'] = …` and the same through a stable alias of `this` all
// replace the method the class declares, so the declaration no longer says what the updater returns. A subclass can
// also override any member that is not private.
func isStableMethod(declaration *ast.Node, typeChecker *checker.Checker) bool {
	if isOverridableMethod(declaration) {
		return false
	}
	owner := tsx.Parent(declaration)
	if !ast.IsClassLike(owner) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	name := declaration.Name().Text()
	assigned := false
	var visit func(node *ast.Node, directMember bool, reboundFunction *ast.Node)
	visit = func(node *ast.Node, directMember bool, reboundFunction *ast.Node) {
		if assigned {
			return
		}
		// A nested class owns its own instance, so a member write there is not a write to this class.
		if node != owner && ast.IsClassLike(node) {
			return
		}
		// A non-arrow nested function rebinds `this`, but an alias of the class instance it closes over still writes
		// this class's member.
		rebound := reboundFunction
		if rebound == nil && node != owner && !directMember && ast.IsFunctionLike(node) && !ast.IsArrowFunction(node) {
			rebound = node
		}
		var target *ast.Node
		if ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			target = skipOuterExpressions(node.AsBinaryExpression().Left)
		}
		if target != nil && (ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target)) {
			position := target.Pos()
			receiver := UnwrapStableAlias(expressionOf(target), typeChecker, &position)
			reboundThis := rebound != nil &&
				receiver.Kind == ast.KindThisKeyword &&
				receiver.Pos() >= rebound.Pos() &&
				receiver.End() <= rebound.End()
			if member, ok := coresyntaxast.StaticMemberName(target); ok && member == name && receiver.Kind == ast.KindThisKeyword && !reboundThis {
				assigned = true
				return
			}
		}
		tsx.ForEachChild(node, func(child *ast.Node) { visit(child, false, rebound) })
	}
	tsx.ForEachChild(owner, func(child *ast.Node) { visit(child, true, nil) })
	return !assigned
}

// An object literal the expression names still holds the method a call resolves to, as long as the binding is stable
// and no statement before the call replaces the member.
func isStableMember(owner *ast.Node, name string, typeChecker *checker.Checker, before int) bool {
	written := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if written {
			return
		}
		if node.Pos() >= before {
			return
		}
		var target *ast.Node
		if ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			target = skipOuterExpressions(node.AsBinaryExpression().Left)
		}
		if target != nil && target.Pos() < before && (ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target)) {
			position := target.Pos()
			if member, ok := coresyntaxast.StaticMemberName(target); ok && member == name &&
				UnwrapStableAlias(expressionOf(target), typeChecker, &position) == owner {
				written = true
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(ast.GetSourceFileOfNode(owner).AsNode())
	return !written
}

// objectLiteralMethod returns nil where the TS returns undefined.
func objectLiteralMethod(expression *ast.Node, typeChecker *checker.Checker, name string) *ast.Node {
	owner := UnwrapStableAlias(expression, typeChecker, nil)
	if !ast.IsObjectLiteralExpression(owner) {
		return nil
	}
	for _, property := range owner.Properties() {
		if ast.IsMethodDeclaration(property) && ast.IsIdentifier(property.Name()) && property.Name().Text() == name {
			if !isStableMember(owner, name, typeChecker, expression.Pos()) {
				return nil
			}
			if property.Body() != nil {
				return property
			}
			return nil
		}
	}
	return nil
}

// ResolveCallable ports resolveCallable; nil when undefined.
func ResolveCallable(expression *ast.Node, typeChecker *checker.Checker) *CallableBody {
	value := UnwrapStableAlias(expression, typeChecker, nil)
	if IsSignalUpdater(value) {
		if value.Body() != nil {
			return value
		}
		return nil
	}
	if ast.IsIdentifier(value) {
		symbol := typeChecker.GetSymbolAtLocation(value)
		var declaration *ast.Node
		if symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration != nil &&
			ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(value) &&
			ast.IsFunctionDeclaration(declaration) &&
			declaration.Body() != nil &&
			!taintpath.IsReassigned(ast.GetSourceFileOfNode(value).AsNode(), symbol, typeChecker, false, nil) {
			return declaration
		}
	}
	if ast.IsPropertyAccessExpression(value) && ast.IsIdentifier(value.Name()) {
		if expressionOf(value).Kind == ast.KindThisKeyword {
			declaration := DeclarationOf(value.Name(), typeChecker)
			if declaration != nil &&
				ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(value) &&
				ast.IsMethodDeclaration(declaration) &&
				declaration.Body() != nil &&
				isStableMethod(declaration, typeChecker) {
				return declaration
			}
		} else if method := objectLiteralMethod(expressionOf(value), typeChecker, value.Name().Text()); method != nil {
			return method
		}
	}
	return nil
}

// ResolveUpdater ports resolveUpdater (SignalUpdater is CallableBody); nil when undefined.
func ResolveUpdater(argument *ast.Node, typeChecker *checker.Checker) *CallableBody {
	callable := ResolveCallable(argument, typeChecker)
	if callable != nil && IsSignalUpdater(callable) {
		return callable
	}
	return nil
}

// A concise body is the parameter itself, or every `return` hands it back and the block ends with one.
func returnsParameter(body *ast.Node, parameter *ast.Node, typeChecker *checker.Checker) bool {
	isParameter := func(value *ast.Node) bool {
		name := skipOuterExpressions(value)
		return ast.IsIdentifier(name) && DeclarationOf(name, typeChecker) == parameter
	}
	if !ast.IsBlock(body) {
		return isParameter(body)
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
		return false
	}
	same := true
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			same = same && node.Expression() != nil && isParameter(node.Expression())
		}
		tsx.ForEachChild(node, visit)
	}
	tsx.ForEachChild(body, visit)
	return same
}

// The function-like nodes that run while the updater runs: an immediately invoked function up to its first
// suspension, each callback a synchronous API invokes, and every callable the reached code calls by name. A closure
// nothing reaches, and a handler a scheduler holds for later, do not run during the updater.
func SynchronousCallables(body *ast.Node, typeChecker *checker.Checker) *jskit.Set[*ast.Node] {
	reached := jskit.NewSet[*ast.Node]()
	queue := []*ast.Node{body}
	reached.Add(body)
	enqueue := func(candidate *ast.Node) {
		if candidate == nil || reached.Has(candidate) || IsGeneratorCallable(candidate) {
			return
		}
		reached.Add(candidate)
		queue = append(queue, candidate)
	}
	for index := 0; index < len(queue); index++ {
		current := queue[index]
		suspendAt, suspends := 0, false
		if coresyntaxast.IsAsyncFunction(current) {
			suspendAt, suspends = firstSuspensionEnd(current)
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if (suspends && node.Pos() >= suspendAt) || (node != current && ast.IsFunctionLike(node)) {
				return
			}
			if ast.IsCallExpression(node) {
				enqueue(ResolveCallable(expressionOf(node), typeChecker))
				if isSynchronousCallbackCall(node, typeChecker) {
					for _, argument := range tsx.Arguments(node) {
						enqueue(ResolveCallable(argument, typeChecker))
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		tsx.ForEachChild(current, visit)
	}
	return reached
}

func isParameterReassignedInBody(body *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	reassigned := false
	reachable := SynchronousCallables(body, typeChecker)
	var walk func(node *ast.Node, suspendAt int, suspends bool)
	walk = func(node *ast.Node, suspendAt int, suspends bool) {
		if reassigned || (suspends && node.Pos() >= suspendAt) {
			return
		}
		if node != body && ast.IsFunctionLike(node) {
			// A nested function that runs when the updater runs can still assign the parameter it closes over; one that
			// is never called, or only runs after a suspension, cannot.
			if !reachable.Has(node) {
				return
			}
			nestedSuspendAt, nestedSuspends := 0, false
			if coresyntaxast.IsAsyncFunction(node) {
				nestedSuspendAt, nestedSuspends = firstSuspensionEnd(node)
			}
			tsx.ForEachChild(node, func(child *ast.Node) { walk(child, nestedSuspendAt, nestedSuspends) })
			return
		}
		if ast.IsIdentifier(node) && node.Text() == symbol.Name && ast.IsAssignmentTarget(node) {
			assigned := sharedmisc.SymbolOf(node, typeChecker)
			if assigned == symbol {
				reassigned = true
			}
			return
		}
		if ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			target := skipOuterExpressions(node.AsBinaryExpression().Left)
			if ast.IsIdentifier(target) && typeChecker.GetSymbolAtLocation(target) == symbol {
				reassigned = true
				return
			}
		}
		if IsIncrementOrDecrement(node) {
			var operand *ast.Node
			if ast.IsPrefixUnaryExpression(node) {
				operand = node.AsPrefixUnaryExpression().Operand
			} else {
				operand = node.AsPostfixUnaryExpression().Operand
			}
			target := skipOuterExpressions(operand)
			if ast.IsIdentifier(target) && typeChecker.GetSymbolAtLocation(target) == symbol {
				reassigned = true
			}
		}
		tsx.ForEachChild(node, func(child *ast.Node) { walk(child, suspendAt, suspends) })
	}
	walk(body, 0, false)
	return reassigned
}

// The parameter an updater hands straight back, which the setter's reference comparison then sees as no change.
// SameValueUpdater ports sameValueUpdater; returns the value parameter declaration, nil when undefined.
func SameValueUpdater(updater *CallableBody, typeChecker *checker.Checker) *ast.Node {
	if updater == nil || updater.Body() == nil || !IsAnalyzableCallable(updater) {
		return nil
	}
	parameter := valueParameter(updater)
	if parameter == nil || !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(parameter.Name())
	if symbol != nil &&
		returnsParameter(updater.Body(), parameter, typeChecker) &&
		!isParameterReassignedInBody(updater.Body(), symbol, typeChecker) {
		return parameter
	}
	return nil
}
