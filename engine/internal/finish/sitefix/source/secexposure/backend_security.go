// Port of lib/security/site-fixes/backend-security-fixes.ts.
package secexposure

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const helmetName = "helmet"

func unwrapAwait(expression *ast.Node) *ast.Node {
	value := callsyntax.SkipOuterExpressions(expression)
	for value != nil && ast.IsAwaitExpression(value) {
		value = callsyntax.SkipOuterExpressions(value.Expression())
	}
	return value
}

func createsServerApp(initializer *ast.Node) bool {
	if initializer == nil {
		return false
	}
	value := unwrapAwait(initializer)
	if value == nil || !ast.IsCallExpression(value) {
		return false
	}
	callee := value.Expression()
	if ast.IsIdentifier(callee) {
		return callee.Text() == "express"
	}
	return ast.IsPropertyAccessExpression(callee) &&
		ast.IsIdentifier(callee.Expression()) &&
		callee.Expression().Text() == "NestFactory" &&
		callee.Name().Text() == "create"
}

func appStatement(source *ast.SourceFile, appName string) *ast.Node {
	var matches []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil {
			return
		}
		if ast.IsVariableDeclaration(node) &&
			ast.IsIdentifier(node.Name()) &&
			node.Name().Text() == appName &&
			createsServerApp(node.Initializer()) {
			matches = append(matches, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	if len(matches) != 1 {
		return nil
	}
	list := tsx.Parent(matches[0])
	if list == nil {
		return nil
	}
	stmt := tsx.Parent(list)
	if stmt != nil && ast.IsVariableStatement(stmt) {
		return stmt
	}
	return nil
}

func isRequireStatement(stmt *ast.Node) bool {
	if !ast.IsVariableStatement(stmt) {
		return false
	}
	for _, decl := range stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		init := decl.Initializer()
		if init == nil {
			continue
		}
		value := callsyntax.SkipOuterExpressions(init)
		if value != nil && ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) && value.Expression().Text() == "require" {
			return true
		}
	}
	return false
}

func helmetImportEdit(source *ast.SourceFile, newline string, app *ast.Node) (sitefix.Edit, bool) {
	stmts := tsx.Statements(source.AsNode())
	var lastImport *ast.Node
	hasImportEquals := false
	for _, stmt := range stmts {
		if ast.IsImportDeclaration(stmt) {
			lastImport = stmt
		}
		if ast.IsImportEqualsDeclaration(stmt) {
			hasImportEquals = true
		}
	}
	if lastImport != nil {
		return fixkit.NewImportInsertion(source.Text(), source, []*ast.Node{lastImport}, []string{"import helmet from 'helmet';"}), true
	}
	if hasImportEquals {
		return sitefix.Edit{}, false
	}
	var lastRequire *ast.Node
	for _, stmt := range stmts {
		if stmt.End() <= app.Pos() && isRequireStatement(stmt) {
			lastRequire = stmt
		}
	}
	if lastRequire == nil {
		return sitefix.Edit{}, false
	}
	end := fixkit.EndOfLineComments(source.Text(), lastRequire.End())
	return sitefix.Edit{Start: end, End: end, NewText: newline + "const helmet = require('helmet');"}, true
}

func expressHelmetFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := source.Text()
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := callee.Expression()
	if !ast.IsIdentifier(receiver) || fixkit.NameTaken(source, helmetName) {
		return nil
	}
	if requestsql.ImportsModule(source, "@nestjs/platform-fastify") {
		return nil
	}
	statement := appStatement(source, receiver.Text())
	if statement == nil {
		return nil
	}
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	importInsertion, ok := helmetImportEdit(source, newline, statement)
	if !ok {
		return nil
	}
	indentation := fixkit.IndentationAt(text, fixkit.Start(source, statement))
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			importInsertion,
			{Start: statement.End(), End: statement.End(), NewText: newline + indentation + receiver.Text() + ".use(helmet());"},
		},
		Note: "Install the `helmet` package (`npm install helmet`).",
	}
}
