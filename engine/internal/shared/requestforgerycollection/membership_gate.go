// A path built from a request value that a project lookup helper has already matched against a collection the caller
// does not supply, with an early exit when the lookup found nothing (see `memberOnlyParameters`). The collection's
// entries are not checked, so the finding stays visible with a reason.
package requestforgerycollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const MembershipGateReason = "The value is matched by a lookup helper against a collection the request does not supply before this path is built. Confirm the collection holds only intended file names."

// symbolOf returns nil where the TypeScript returns undefined.
func symbolOf(node *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if ast.IsIdentifier(node) {
		return typeChecker.GetSymbolAtLocation(node)
	}
	return nil
}

// `value == null`, `value === undefined`, `!value` and `||` chains with one of these, true only
// when `value` is null or undefined (or, for `!value`, falsy: reaching past the check proves a
// value that is neither).
func impliesNullish(condition *ast.Node, result *ast.Symbol, typeChecker *checker.Checker) bool {
	value := strip(condition)
	if ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return symbolOf(strip(tsx.Unreparse(value.AsPrefixUnaryExpression().Operand)), typeChecker) == result
	}
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator == ast.KindBarBarToken {
		return impliesNullish(tsx.Unreparse(binary.Left), result, typeChecker) ||
			impliesNullish(tsx.Unreparse(binary.Right), result, typeChecker)
	}
	if operator != ast.KindEqualsEqualsToken {
		return false
	}
	left := strip(tsx.Unreparse(binary.Left))
	right := strip(tsx.Unreparse(binary.Right))
	isNullLiteral := func(node *ast.Node) bool {
		return node.Kind == ast.KindNullKeyword || (ast.IsIdentifier(node) && node.Text() == "undefined")
	}
	return (symbolOf(left, typeChecker) == result && isNullLiteral(right)) ||
		(symbolOf(right, typeChecker) == result && isNullLiteral(left))
}

func exitsAlways(branch *ast.Node) bool {
	if ast.IsReturnStatement(branch) || ast.IsThrowStatement(branch) {
		return true
	}
	var last *ast.Node
	if ast.IsBlock(branch) {
		last = lastStatement(branch)
	}
	return last != nil && (ast.IsReturnStatement(last) || ast.IsThrowStatement(last))
}

func blockExits(block *ast.Node) bool {
	last := lastStatement(block)
	return last != nil && (ast.IsReturnStatement(last) || ast.IsThrowStatement(last))
}

// lastStatement is `block.statements.at(-1)`, nil where JavaScript gives undefined.
func lastStatement(block *ast.Node) *ast.Node {
	statements := tsx.Statements(block)
	if len(statements) == 0 {
		return nil
	}
	return statements[len(statements)-1]
}

// storedResultOf is the `{ symbol, statement, awaited }` object storedResult returns.
type storedResultOf struct {
	symbol    *ast.Symbol
	statement *ast.Node
	awaited   bool
}

// The call, the variable that receives its result, and the statement that assigns it, when the
// result is stored by `const r = [await] call()`, `let r = ...` or a single `r = [await] call();`.
// Nil where the TypeScript returns undefined.
func storedResult(call *ast.Node, typeChecker *checker.Checker) *storedResultOf {
	node := call
	awaited := false
	for tsx.Parent(node) != nil &&
		(ast.IsParenthesizedExpression(tsx.Parent(node)) || ast.IsAwaitExpression(tsx.Parent(node)) || ast.IsAsExpression(tsx.Parent(node))) {
		node = tsx.Parent(node)
		awaited = awaited || ast.IsAwaitExpression(node)
	}
	parent := tsx.Parent(node)
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == node && ast.IsIdentifier(parent.Name()) {
		statement := parent.Parent.Parent
		symbol := typeChecker.GetSymbolAtLocation(parent.Name())
		if symbol != nil && ast.IsVariableStatement(statement) {
			return &storedResultOf{symbol: symbol, statement: statement, awaited: awaited}
		}
		return nil
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		left := tsx.Unreparse(binary.Left)
		if tsx.Unreparse(binary.Right) == node &&
			binary.OperatorToken.Kind == ast.KindEqualsToken &&
			ast.IsIdentifier(left) &&
			ast.IsExpressionStatement(tsx.Parent(parent)) {
			symbol := typeChecker.GetSymbolAtLocation(left)
			if symbol != nil {
				return &storedResultOf{symbol: symbol, statement: tsx.Parent(parent), awaited: awaited}
			}
			return nil
		}
	}
	return nil
}

func writesTo(scope *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) int {
	writes := 0
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			if binary.OperatorToken.Kind >= ast.KindFirstAssignment &&
				binary.OperatorToken.Kind <= ast.KindLastAssignment &&
				symbolOf(strip(tsx.Unreparse(binary.Left)), typeChecker) == symbol {
				writes++
			}
		}
		if ast.IsVariableDeclaration(node) && node.Initializer() != nil && typeChecker.GetSymbolAtLocation(node.Name()) == symbol {
			writes++
		}
		var operand *ast.Node
		if ast.IsPostfixUnaryExpression(node) {
			operand = node.AsPostfixUnaryExpression().Operand
		} else if ast.IsPrefixUnaryExpression(node) {
			prefix := node.AsPrefixUnaryExpression()
			if prefix.Operator == ast.KindPlusPlusToken || prefix.Operator == ast.KindMinusMinusToken {
				operand = prefix.Operand
			}
		}
		if operand != nil && symbolOf(strip(tsx.Unreparse(operand)), typeChecker) == symbol {
			writes++
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return writes
}

// An `if (result == null) { ...; return }` among the statements after the assignment in its
// block, which the sink follows either inside that block or after the `try` that holds the block,
// in the same block as the `try` so that reaching the sink means the `try` ran.
func followsNullishExit(sink *ast.Node, assignment *ast.Node, result *ast.Symbol, typeChecker *checker.Checker) bool {
	block := tsx.Parent(assignment)
	if !ast.IsBlock(block) {
		return false
	}
	file := ast.GetSourceFileOfNode(sink)
	sinkStart := tsx.Start(file, sink)
	blockStatements := tsx.Statements(block)
	later := blockStatements[indexOfNode(blockStatements, assignment)+1:]
	var exit *ast.Node
	for _, statement := range later {
		if ast.IsIfStatement(statement) &&
			impliesNullish(tsx.Unreparse(statement.Expression()), result, typeChecker) &&
			exitsAlways(statement.AsIfStatement().ThenStatement) &&
			statement.End() <= sinkStart {
			exit = statement
			break
		}
	}
	if exit == nil {
		return false
	}
	if sinkStart >= tsx.Start(file, block) && sink.End() <= block.End() {
		return true
	}
	tryStatement := tsx.Parent(block)
	if !ast.IsTryStatement(tryStatement) || tryStatement.AsTryStatement().TryBlock != block {
		return false
	}
	enclosing := tsx.Parent(tryStatement)
	if !ast.IsBlock(enclosing) && !ast.IsSourceFile(enclosing) {
		return false
	}
	afterTry := sinkStart >= tryStatement.End() && sink.End() <= enclosing.End()
	catchClause := tryStatement.AsTryStatement().CatchClause
	handlerExits := catchClause == nil || blockExits(catchClause.AsCatchClause().Block)
	return afterTry && handlerExits
}

func IsMembershipGated(sink *ast.Node, expression *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	owner := tsx.FindAncestor(sink, ast.IsFunctionLike)
	if owner == nil || owner.Body() == nil {
		return false
	}
	body := owner.Body()
	// A traced property read such as `req.body.tail` is its own request value that no lookup checked.
	inputs := []*ast.Node{}
	for _, value := range queryloopsguard.ReferencedValues(expression) {
		if context.Taint.Trace(value, model.SinkKindPath, nil) != nil {
			inputs = append(inputs, value)
		}
	}
	if len(inputs) == 0 {
		return false
	}
	summaries := queryloopsguard.FunctionSummaries(context.Program.TS)
	file := ast.GetSourceFileOfNode(sink)
	sinkStart := tsx.Start(file, sink)
	calls := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) && node.End() <= sinkStart {
			calls = append(calls, node)
		}
		if node == body || !ast.IsFunctionLike(node) {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(body)
	for _, input := range inputs {
		var inputSymbol *ast.Symbol
		if ast.IsIdentifier(input) {
			inputSymbol = typeChecker.GetSymbolAtLocation(input)
		}
		if inputSymbol == nil || isReassigned(body, inputSymbol, typeChecker) {
			return false
		}
		someCall := false
		for _, call := range calls {
			summary := summaries.SummaryOfCall(call)
			var stored *storedResultOf
			if summary != nil && passesAsKey(call, summary.MemberOnlyParameters, inputSymbol, typeChecker) {
				stored = storedResult(call, typeChecker)
			}
			if summary == nil || stored == nil {
				continue
			}
			isAsync := coresyntaxast.HasBitFlag(ast.GetCombinedModifierFlags(summary.Declaration), ast.ModifierFlagsAsync)
			if isAsync && !stored.awaited {
				continue
			}
			if writesTo(body, stored.symbol, typeChecker) == 1 &&
				followsNullishExit(sink, stored.statement, stored.symbol, typeChecker) {
				someCall = true
				break
			}
		}
		if !someCall {
			return false
		}
	}
	return true
}

// passesAsKey reports whether the call passes the input to a parameter that is only read through members.
func passesAsKey(call *ast.Node, memberOnlyParameters []int, inputSymbol *ast.Symbol, typeChecker *checker.Checker) bool {
	for _, index := range memberOnlyParameters {
		argument := nodeAt(tsx.Arguments(call), index)
		if argument != nil {
			argument = strip(argument)
		}
		if argument != nil && symbolOf(argument, typeChecker) == inputSymbol {
			return true
		}
	}
	return false
}
