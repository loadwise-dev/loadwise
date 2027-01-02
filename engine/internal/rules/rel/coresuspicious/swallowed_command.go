package coresuspicious

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/binder"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A standalone script has no checker. Its entry block and logging callbacks can
// still shadow a module binding, so use the nearest lexical declaration.
func commandBinding(identifier *ast.Node) *ast.Symbol {
	const runtime = ast.SymbolFlagsValue | ast.SymbolFlagsExportValue | ast.SymbolFlagsAlias
	for scope := identifier.Parent; scope != nil; scope = scope.Parent {
		if symbol := scope.Locals()[identifier.Text()]; symbol != nil && symbol.Flags&runtime != 0 {
			return symbol
		}
	}
	return nil
}

func commandGlobal(context *rule.Context, node *ast.Node, name string) bool {
	if context.Checker != nil {
		return coresyntaxast.IsUnshadowedGlobal(node, name, context.Checker)
	}
	return isIdentifierNamed(node, name) && commandBinding(node) == nil
}

// Direct invocation in Node compares the module URL with the script path in argv[1].
func commandEntry(context *rule.Context, condition *ast.Node) bool {
	if perfmisc.IsImportMetaMember(condition, "main") {
		return true
	}
	if !ast.IsBinaryExpression(condition) || condition.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return false
	}
	comparison := condition.AsBinaryExpression()
	module, script := comparison.Left, comparison.Right
	if !perfmisc.IsImportMetaMember(module, "url") {
		module, script = script, module
	}
	if !perfmisc.IsImportMetaMember(module, "url") || !ast.IsTemplateExpression(script) {
		return false
	}
	template := script.AsTemplateExpression()
	if template.Head.Text() != "file://" || len(template.TemplateSpans.Nodes) != 1 {
		return false
	}
	span := template.TemplateSpans.Nodes[0].AsTemplateSpan()
	if span.Literal.Text() != "" || !ast.IsElementAccessExpression(span.Expression) {
		return false
	}
	argument := span.Expression.AsElementAccessExpression()
	args := expressionOf(span.Expression)
	return ast.IsNumericLiteral(argument.ArgumentExpression) && argument.ArgumentExpression.Text() == "1" &&
		ast.IsPropertyAccessExpression(args) && args.Name().Text() == "argv" &&
		commandGlobal(context, args.Expression(), "process")
}

// The only action at the script entry point reports completion on success and merely prints
// the rejection on failure. An explicit status, even set elsewhere in the file, defeats this proof.
func logsCommandFailure(context *rule.Context, call, callback *ast.Node) bool {
	statement := tsx.Parent(call)
	if !ast.IsExpressionStatement(statement) || !ast.IsBlock(statement.Parent) {
		return false
	}
	block := statement.Parent
	if !ast.IsIfStatement(block.Parent) || block.Parent.Parent != context.File.AsNode() {
		return false
	}
	guard := block.Parent.AsIfStatement()
	if guard.ThenStatement != block || guard.ElseStatement != nil || last(tsx.Statements(context.File.AsNode())) != block.Parent {
		return false
	}
	statements := tsx.Statements(block)
	if last(statements) != statement {
		return false
	}
	if context.Checker == nil {
		// Avoid a named function expression's private self-binding. Only the
		// direct-entry candidate needs binding, not every standalone source.
		if !ast.IsArrowFunction(callback) {
			return false
		}
		binder.BindSourceFile(context.File)
		if len(context.File.BindDiagnostics()) != 0 {
			return false
		}
	}
	if !commandEntry(context, guard.Expression) {
		return false
	}
	for _, setup := range statements[:len(statements)-1] {
		if !ast.IsVariableStatement(setup) {
			return false
		}
	}
	errorName, logger := rejectionLogger(callback)
	if logger == nil || !commandLog(context, logger, "error") || !isIdentifierNamed(tsx.Arguments(logger)[0], errorName.Text()) {
		return false
	}
	if !ast.IsPropertyAccessExpression(expressionOf(call)) || len(tsx.Arguments(call)) != 1 {
		return false
	}
	return logsCommandCompletion(context, expressionOf(expressionOf(call))) && !hasExitHandling(context)
}

func logsCommandCompletion(context *rule.Context, chain *ast.Node) bool {
	if !ast.IsCallExpression(chain) || len(tsx.Arguments(chain)) != 1 {
		return false
	}
	then := expressionOf(chain)
	if !ast.IsPropertyAccessExpression(then) || then.Name().Text() != "then" || !ast.IsCallExpression(expressionOf(then)) {
		return false
	}
	if !localAsyncCommand(context, expressionOf(expressionOf(then))) {
		return false
	}
	success := tsx.Arguments(chain)[0]
	if !ast.IsArrowFunction(success) || len(tsx.Parameters(success)) != 0 {
		return false
	}
	done := success.Body()
	if ast.IsBlock(done) {
		if len(tsx.Statements(done)) != 1 || !ast.IsExpressionStatement(tsx.Statements(done)[0]) {
			return false
		}
		done = expressionOf(tsx.Statements(done)[0])
	}
	return ast.IsCallExpression(done) && commandLog(context, done, "log") && ast.IsStringLiteral(tsx.Arguments(done)[0])
}

func localAsyncCommand(context *rule.Context, entry *ast.Node) bool {
	if !ast.IsIdentifier(entry) {
		return false
	}
	var action *ast.Node
	if context.Checker == nil {
		symbol := commandBinding(entry)
		if symbol == nil || len(symbol.Declarations) != 1 {
			return false
		}
		action = symbol.Declarations[0]
	} else if symbol := context.Checker.GetSymbolAtLocation(entry); symbol != nil {
		action = symbol.ValueDeclaration
	}
	if action == nil || ast.GetSourceFileOfNode(action) != context.File {
		return false
	}
	if ast.IsVariableDeclaration(action) {
		if !coresyntaxast.IsConstDeclaration(action) {
			return false
		}
		action = action.Initializer()
	}
	return action != nil && (ast.IsArrowFunction(action) || (ast.IsFunctionDeclaration(action) &&
		action.AsFunctionDeclaration().AsteriskToken == nil)) && coresyntaxast.IsAsyncFunction(action)
}

func commandLog(context *rule.Context, call *ast.Node, name string) bool {
	access := expressionOf(call)
	return len(tsx.Arguments(call)) == 1 && ast.IsPropertyAccessExpression(access) && access.Name().Text() == name &&
		commandGlobal(context, expressionOf(access), "console")
}

func denoRuntime(context *rule.Context, node *ast.Node) bool {
	if isIdentifierNamed(node, "Deno") {
		return !sharedmisc.IsPropertyNamePosition(node) && commandGlobal(context, node, "Deno")
	}
	member, _ := coresyntaxast.StaticMemberName(node)
	return member == "Deno" && commandGlobal(context, expressionOf(node), "globalThis")
}

func hasExitHandling(context *rule.Context) bool {
	handled := false
	walkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if isIdentifierNamed(node, "Deno") || isIdentifierNamed(node, "process") {
			if sharedmisc.IsTypeOnlyReference(node) || (ast.IsDeclarationName(node) && !ast.IsShorthandPropertyAssignment(node.Parent)) {
				return false
			}
		}
		if ast.IsStringLiteralLike(node) && (node.Text() == "node:process" || node.Text() == "process") {
			handled = true
		}
		if denoRuntime(context, node) {
			// Passing the runtime on or indexing it dynamically can hide exit handling.
			parent := tsx.Parent(node)
			member, known := coresyntaxast.StaticMemberName(parent)
			handled = !known || expressionOf(parent) != node || member == "exitCode" || member == "exit"
		}
		if isIdentifierNamed(node, "process") {
			parent := tsx.Parent(node)
			handled = !ast.IsPropertyAccessExpression(parent) || expressionOf(parent) != node ||
				(parent.Name().Text() != "env" && parent.Name().Text() != "argv")
		}
		return handled
	})
	return handled
}
