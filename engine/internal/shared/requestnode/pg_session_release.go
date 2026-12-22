// Port of lib/performance/datastores/pg-session-release.ts.
package requestnode

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// SessionReleaseContext is the SessionReleaseContext interface.
type SessionReleaseContext struct {
	Context *rule.Context
	// IsCheckout, IsClientQuery: TS (call, pool|client) => boolean.
	IsCheckout    func(call *ast.Node, pool *ast.Node) bool
	IsClientQuery func(call *ast.Node, client *ast.Node) bool
	// QueryText returns ok false where TypeScript returns undefined.
	QueryText func(call *ast.Node) (string, bool)
}

var eventMethods = []string{"on", "once", "off", "addListener", "removeListener"}

// sliceTo is items.slice(0, end), with the negative end of JavaScript's slice.
func sliceTo(items []*ast.Node, end int) []*ast.Node {
	if end < 0 {
		end = max(len(items)+end, 0)
	}
	return items[:min(end, len(items))]
}

// expressionCall returns nil where TypeScript returns undefined.
func expressionCall(statement *ast.Node) *ast.Node {
	if !ast.IsExpressionStatement(statement) {
		return nil
	}
	expression := skipOuterExpressions(statement.Expression())
	call := expression
	if ast.IsAwaitExpression(expression) {
		call = skipOuterExpressions(expression.Expression())
	}
	if ast.IsCallExpression(call) {
		return call
	}
	return nil
}

// checkoutDeclaration returns the VariableStatement, or nil where TypeScript returns undefined.
func checkoutDeclaration(declaration *ast.Node, probe SessionReleaseContext) *ast.Node {
	if declaration.Initializer() == nil || !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return nil
	}
	acquisition := skipOuterExpressions(declaration.Initializer())
	if !ast.IsAwaitExpression(acquisition) {
		return nil
	}
	call := skipOuterExpressions(acquisition.Expression())
	if !ast.IsCallExpression(call) {
		return nil
	}
	access := skipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access) {
		return nil
	}
	if name, ok := coresyntaxast.StaticMemberName(access); !ok || name != "connect" {
		return nil
	}
	if len(tsx.Arguments(call)) > 0 || !probe.IsCheckout(call, access.Expression()) {
		return nil
	}
	statement := declaration.Parent.Parent
	if ast.IsVariableStatement(statement) && len(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) == 1 {
		return statement
	}
	return nil
}

// visiblePath: ok is false where TypeScript returns undefined.
func visiblePath(start *ast.Node, end *ast.Node) (path []*ast.Node, ok bool) {
	block := tsx.Parent(start)
	if !ast.IsBlock(block) {
		return nil, false
	}
	blockStatements := tsx.Statements(block)
	statementsAfterCheckout := blockStatements[slices.Index(blockStatements, start)+1:]
	if tsx.Parent(end) == block {
		return sliceTo(statementsAfterCheckout, slices.Index(statementsAfterCheckout, end)), true
	}
	cleanup := tsx.Parent(end)
	if !ast.IsBlock(cleanup) || !ast.IsTryStatement(cleanup.Parent) {
		return nil, false
	}
	attempt := cleanup.Parent
	// The successful path reaches finally without executing the error handler.
	if attempt.Parent != block || attempt.AsTryStatement().FinallyBlock != cleanup {
		return nil, false
	}
	position := slices.Index(statementsAfterCheckout, attempt)
	if position < 0 {
		return nil, false
	}
	cleanupStatements := tsx.Statements(cleanup)
	path = append(path, statementsAfterCheckout[:position]...)
	path = append(path, tsx.Statements(attempt.AsTryStatement().TryBlock)...)
	path = append(path, sliceTo(cleanupStatements, slices.Index(cleanupStatements, end))...)
	return path, true
}

func statementMentionsClient(statement *ast.Node, client *ast.Symbol, context *rule.Context) bool {
	if ast.IsIdentifier(statement) &&
		statement.Text() == client.Name &&
		context.Checker.GetSymbolAtLocation(statement) == client {
		return true
	}
	return tsx.ForEachChildUntil(statement, func(child *ast.Node) bool {
		return statementMentionsClient(child, client, context)
	})
}

// visibleClientSql: ok is false where TypeScript returns undefined.
func visibleClientSql(statement *ast.Node, client *ast.Symbol, probe SessionReleaseContext) (sql string, ok bool) {
	call := expressionCall(statement)
	var access *ast.Node
	if call != nil {
		access = skipOuterExpressions(call.Expression())
	}
	if access == nil || (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) {
		return "", false
	}
	if probe.Context.Checker.GetSymbolAtLocation(skipOuterExpressions(access.Expression())) != client {
		return "", false
	}
	method, hasMethod := coresyntaxast.StaticMemberName(access)
	if hasMethod && slices.Contains(eventMethods, method) {
		for _, argument := range tsx.Arguments(call) {
			if statementMentionsClient(argument, client, probe.Context) {
				return "", false
			}
		}
		return "", true
	}
	if hasMethod && method == "query" &&
		ast.IsExpressionStatement(statement) &&
		ast.IsAwaitExpression(skipOuterExpressions(statement.Expression())) &&
		probe.IsClientQuery(call, access.Expression()) {
		return probe.QueryText(call)
	}
	return "", false
}

// releaseStatement returns nil where TypeScript returns undefined.
func releaseStatement(call *ast.Node) *ast.Node {
	parent := tsx.Parent(call)
	if ast.IsExpressionStatement(parent) {
		return parent
	}
	if ast.IsAwaitExpression(parent) && ast.IsExpressionStatement(tsx.Parent(parent)) {
		return tsx.Parent(parent)
	}
	return nil
}

// EffectsAtOrdinaryRelease is effectsAtOrdinaryRelease: follow only straight-line operations and an explicit finally
// block on one local checkout. Unknown control flow or a reference that could hand off the client ends the proof. The
// result is nil where TypeScript returns undefined.
func EffectsAtOrdinaryRelease(call *ast.Node, receiver *ast.Node, probe SessionReleaseContext) *SessionEffects {
	if destroy := astkit.Argument(call, 0); destroy != nil && skipOuterExpressions(destroy).Kind != ast.KindFalseKeyword {
		return nil
	}
	client := probe.Context.Checker.GetSymbolAtLocation(receiver)
	var declaration *ast.Node
	if client != nil {
		declaration = client.ValueDeclaration
	}
	end := releaseStatement(call)
	if client == nil || declaration == nil || !ast.IsVariableDeclaration(declaration) || end == nil {
		return nil
	}
	start := checkoutDeclaration(declaration, probe)
	if start == nil {
		return nil
	}
	statements, ok := visiblePath(start, end)
	if !ok {
		return nil
	}
	if ast.IsBlock(start.Parent) {
		for _, statement := range tsx.Statements(start.Parent) {
			if statement.End() <= tsx.Start(ast.GetSourceFileOfNode(start), start) && statementMentionsClient(statement, client, probe.Context) {
				return nil
			}
		}
	}

	effects := NewSessionEffects()
	for _, statement := range statements {
		if !statementMentionsClient(statement, client, probe.Context) {
			continue
		}
		sql, known := visibleClientSql(statement, client, probe)
		if !known || !RecordSessionEffects(probe.Context.Scan.SQLParser, sql, &effects) {
			return nil
		}
	}
	return &effects
}
