// Port of lib/security/express-router-factories.ts.
package securitybindingsexpress

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ReturnedRouter is returnedRouter of express-router-factories.ts. Only a synchronous factory whose sole return
// is this router can link a mount to its route declarations. Nil stands for undefined.
func ReturnedRouter(factory *ast.Node, checker *checker.Checker) *ast.Node {
	body := factory.Body()
	if body == nil || factory.AsFunctionDeclaration().AsteriskToken != nil || ast.GetCombinedModifierFlags(factory)&ast.ModifierFlagsAsync != 0 {
		return nil
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 {
		return nil
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) {
		return nil
	}
	returned := tsx.Unreparse(last.Expression())
	if returned == nil || !ast.IsIdentifier(returned) {
		return nil
	}
	var router *ast.Node
	if symbol := checker.GetSymbolAtLocation(returned); symbol != nil {
		router = symbol.ValueDeclaration
	}
	if router == nil ||
		!ast.IsVariableDeclaration(router) ||
		router.Parent.Flags&ast.NodeFlagsConst == 0 ||
		router.Parent.Parent.Parent != body {
		return nil
	}
	otherReturn := false
	coresyntaxast.ForEachExecutedNode(body, func(node *ast.Node) {
		if ast.IsReturnStatement(node) && node != last {
			otherReturn = true
		}
	})
	if otherReturn {
		return nil
	}
	return router
}

func importedFactory(value *ast.Node, checker *checker.Checker) *ast.Node {
	call := sharedmisc.UnwrapExpression(value)
	if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
		return nil
	}
	symbol := checker.GetSymbolAtLocation(tsx.Unreparse(call.Expression()))
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	specifier := symbol.Declarations[0]
	if specifier == nil || !ast.IsImportSpecifier(specifier) {
		return nil
	}
	namedImports := specifier.Parent
	importClause := namedImports.Parent
	module := importClause.Parent.ModuleSpecifier()
	if specifier.IsTypeOnly() ||
		importClause.IsTypeOnly() ||
		!ast.IsStringLiteral(module) ||
		!strings.HasPrefix(module.Text(), ".") {
		return nil
	}
	if symbol.Flags&ast.SymbolFlagsAlias == 0 {
		return nil
	}
	factory := checker.GetAliasedSymbol(symbol).ValueDeclaration
	if factory != nil && ast.IsFunctionDeclaration(factory) {
		return factory
	}
	return nil
}

func switchCaseFactories(choose *ast.Node, matches func(expression *ast.Node) bool, checker *checker.Checker) []*ast.Node {
	var factories []*ast.Node
	cases := map[string]bool{}
	for _, clause := range choose.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes {
		if !ast.IsCaseClause(clause) {
			return nil
		}
		caseExpression := tsx.Unreparse(clause.Expression())
		if !ast.IsStringLiteralLike(caseExpression) || cases[caseExpression.Text()] {
			return nil
		}
		cases[caseExpression.Text()] = true
		statements := tsx.Statements(clause)
		if len(statements) != 2 {
			return nil
		}
		set, stop := statements[0], statements[1]
		if !ast.IsExpressionStatement(set) ||
			!ast.IsBreakStatement(stop) ||
			stop.Label() != nil {
			return nil
		}
		assignment := tsx.Unreparse(set.Expression())
		if !ast.IsBinaryExpression(assignment) ||
			assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
			!matches(tsx.Unreparse(assignment.AsBinaryExpression().Left)) {
			return nil
		}
		factory := importedFactory(tsx.Unreparse(assignment.AsBinaryExpression().Right), checker)
		if factory == nil {
			return nil
		}
		factories = append(factories, factory)
	}
	return factories
}

func selectedLoopFactories(statement *ast.Node, block *ast.Node, value *ast.Node, checker *checker.Checker) []*ast.Node {
	if !ast.IsForOfStatement(block.Parent) || !ast.IsSourceFile(block.Parent.Parent) || !ast.IsIdentifier(value) {
		return nil
	}
	blockStatements := tsx.Statements(block)
	position := -1
	for index, candidate := range blockStatements {
		if candidate == statement {
			position = index
			break
		}
	}
	if position < 3 {
		return nil
	}
	declare, choose, guard := blockStatements[position-3], blockStatements[position-2], blockStatements[position-1]
	if !ast.IsVariableStatement(declare) {
		return nil
	}
	declarationList := declare.AsVariableStatement().DeclarationList
	if declarationList.Flags&ast.NodeFlagsLet == 0 ||
		len(declarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		!ast.IsSwitchStatement(choose) ||
		!ast.IsIfStatement(guard) {
		return nil
	}
	guardStatement := guard.AsIfStatement()
	guardExpression := tsx.Unreparse(guardStatement.Expression)
	if guardStatement.ElseStatement != nil ||
		!ast.IsPrefixUnaryExpression(guardExpression) ||
		guardExpression.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken ||
		!ast.IsBlock(guardStatement.ThenStatement) {
		return nil
	}
	loop := block.Parent
	source := sharedmisc.UnwrapExpression(tsx.Unreparse(loop.Expression()))
	providers := source
	if ast.IsIdentifier(source) {
		providers = sharedmisc.ConstInitializer(source, checker)
	}
	selector := sharedmisc.UnwrapExpression(tsx.Unreparse(choose.Expression()))
	loopInitializer := loop.Initializer()
	if providers == nil ||
		!ast.IsCallExpression(providers) ||
		!ast.IsVariableDeclarationList(loopInitializer) ||
		!ast.IsPropertyAccessExpression(selector) ||
		!ast.IsIdentifier(tsx.Unreparse(selector.Expression())) {
		return nil
	}
	selectorSymbol := checker.GetSymbolAtLocation(tsx.Unreparse(selector.Expression()))
	if selectorSymbol == nil || selectorSymbol.ValueDeclaration != loopInitializer.AsVariableDeclarationList().Declarations.Nodes[0] {
		return nil
	}
	binding := declarationList.AsVariableDeclarationList().Declarations.Nodes[0]
	matches := func(expression *ast.Node) bool {
		if !ast.IsIdentifier(expression) {
			return false
		}
		symbol := checker.GetSymbolAtLocation(expression)
		return symbol != nil && symbol.ValueDeclaration == binding
	}
	thenStatements := tsx.Statements(guardStatement.ThenStatement)
	var exit *ast.Node
	if len(thenStatements) > 0 {
		exit = thenStatements[len(thenStatements)-1]
	}
	if binding.Initializer() != nil ||
		!matches(value) ||
		!matches(tsx.Unreparse(guardExpression.AsPrefixUnaryExpression().Operand)) ||
		exit == nil ||
		!ast.IsContinueStatement(exit) ||
		exit.Label() != nil {
		return nil
	}
	return switchCaseFactories(choose, matches, checker)
}

// MountedFactories is mountedFactories of express-router-factories.ts. Link the factory selected at this mount.
// Require a fresh binding, one assignment per case and a guard that skips unassigned iterations.
func MountedFactories(call *ast.Node, checker *checker.Checker) []*ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) != 2 {
		return nil
	}
	prefix, value := tsx.Unreparse(arguments[0]), tsx.Unreparse(arguments[1])
	statement := tsx.Parent(call)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	prefixText := ""
	if ast.IsStringLiteralLike(prefix) {
		prefixText = prefix.Text()
	} else if ast.IsTemplateExpression(prefix) {
		prefixText = prefix.AsTemplateExpression().Head.Text()
	}
	if !strings.HasPrefix(prefixText, "/") {
		return nil
	}
	block := statement.Parent
	if ast.IsSourceFile(block) {
		if factory := importedFactory(value, checker); factory != nil {
			return []*ast.Node{factory}
		}
		return nil
	}
	if ast.IsBlock(block) {
		return selectedLoopFactories(statement, block, value, checker)
	}
	return nil
}
