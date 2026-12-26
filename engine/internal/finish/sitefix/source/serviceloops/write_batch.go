package serviceloops

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/queryloops"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type writePlan struct {
	parameterNames []string
	batchCall      func(list, parameter string) string
	handler        *ast.Node
	used           []string
	typed          bool
}

func planWriteBatch(callee calleeHelper, family string, typed bool) *writePlan {
	declaration := callee.declaration
	source := callee.file.Source
	parameterNames := simpleParameterNames(declaration)
	if !ast.IsBlock(declaration.Body()) || parameterNames == nil {
		return nil
	}
	statements := tsx.Statements(declaration.Body())
	if len(statements) == 0 || len(statements) > 2 {
		return nil
	}
	last := statements[len(statements)-1]
	var lastExpression *ast.Node
	if ast.IsExpressionStatement(last) || ast.IsReturnStatement(last) {
		lastExpression = last.Expression()
	}
	if lastExpression == nil {
		return nil
	}
	call := queryCall(lastExpression)
	var handler *ast.Node
	if call != nil && call.Expression().AsPropertyAccessExpression().Name().Text() == "catch" && len(call.Arguments()) == 1 {
		handler = call.Arguments()[0]
		call = queryCall(call.Expression().Expression())
	}
	if call == nil || len(call.Arguments()) != 1 {
		return nil
	}
	method := call.Expression().AsPropertyAccessExpression().Name().Text()
	receiver := fixkit.TextOf(source, call.Expression().Expression())
	var item *ast.Node
	var batchCall func(list, parameter string) string
	wrapped := func(node *ast.Node) string {
		text := fixkit.TextOf(source, node)
		if ast.IsObjectLiteralExpression(unwrap(node)) {
			return "(" + text + ")"
		}
		return text
	}
	switch {
	case family == "prisma" && method == "create" && len(statements) == 1:
		options := unwrap(call.Arguments()[0])
		if !ast.IsObjectLiteralExpression(options) || len(options.AsObjectLiteralExpression().Properties.Nodes) != 1 {
			return nil
		}
		data := objectProperty(options, "data")
		if data == nil || !ast.IsPropertyAssignment(data) {
			return nil
		}
		literal := unwrap(data.Initializer())
		if ast.IsObjectLiteralExpression(literal) && queryloops.HoldsNestedValue(literal) {
			return nil
		}
		item = data.Initializer()
		dataItem := item
		batchCall = func(list, parameter string) string {
			return receiver + ".createMany({ data: " + list + ".map((" + parameter + ") => " + wrapped(dataItem) + ") })"
		}
	case family == "typeorm" && method == "insert" && len(statements) == 1:
		item = call.Arguments()[0]
		insertedItem := item
		batchCall = func(list, parameter string) string {
			return receiver + ".insert(" + list + ".map((" + parameter + ") => " + wrapped(insertedItem) + "))"
		}
	case family == "typeorm" && method == "save":
		created := createdEntity(source, statements, call, receiver)
		if created == nil {
			return nil
		}
		item = created
		batchCall = func(list, parameter string) string {
			return receiver + ".save(" + list + ".map((" + parameter + ") => " + receiver + ".create(" + fixkit.TextOf(source, created) + ")))"
		}
	default:
		return nil
	}
	var used []string
	for _, name := range parameterNames {
		if references(item, jskit.NewSet(name)) {
			used = append(used, name)
		}
	}
	if len(used) == 0 {
		return nil
	}
	if handler != nil {
		for _, name := range parameterNames {
			if references(handler, jskit.NewSet(name)) {
				return nil
			}
		}
	}
	return &writePlan{
		parameterNames: parameterNames,
		batchCall:      batchCall,
		handler:        handler,
		used:           used,
		typed:          typed,
	}
}

func createdEntity(source *ast.SourceFile, statements []*ast.Node, saveCall *ast.Node, receiver string) *ast.Node {
	argument := unwrap(saveCall.Arguments()[0])
	isCreate := func(node *ast.Node) bool {
		return isMethodCall(node) &&
			node.Expression().AsPropertyAccessExpression().Name().Text() == "create" &&
			fixkit.TextOf(source, node.Expression().Expression()) == receiver &&
			len(node.Arguments()) == 1
	}
	if len(statements) == 1 {
		if isCreate(argument) {
			return argument.Arguments()[0]
		}
		return nil
	}
	first := statements[0]
	if !ast.IsVariableStatement(first) {
		return nil
	}
	decls := first.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 {
		return nil
	}
	decl := decls[0]
	var initializer *ast.Node
	if decl.Initializer() != nil {
		initializer = unwrap(decl.Initializer())
	}
	if !ast.IsIdentifier(decl.Name()) || !ast.IsIdentifier(argument) || argument.Text() != decl.Name().Text() {
		return nil
	}
	if initializer != nil && isCreate(initializer) {
		return initializer.Arguments()[0]
	}
	return nil
}

func writeLines(callee calleeHelper, write *writePlan, itemIndex int, listName string) []string {
	declaration := callee.declaration
	source := callee.file.Source
	indentation := fixkit.IndentationAt(source.Text(), fixkit.Start(source, declaration))
	firstStmt := tsx.Statements(declaration.Body())[0]
	bodyIndentation := fixkit.IndentationAt(source.Text(), fixkit.Start(source, firstStmt))
	parameter := write.parameterNames[itemIndex]
	handlerText := ""
	if write.handler != nil {
		handlerText = ".catch(" + fixkit.TextOf(source, write.handler) + ")"
	}
	return []string{
		indentation + signatureText(source, declaration, batchSignature{"BATCH_NAME", itemIndex, listName, write.typed, "void"}),
		bodyIndentation + "if (!" + listName + ".length) return;",
		bodyIndentation + "await " + write.batchCall(listName, parameter) + handlerText + ";",
		indentation + "}",
	}
}
