package coreresource

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// An unhandled cursor rejection becomes an error on Readable.from itself.
// Require a fresh source returned directly, with no producer-side listeners.
func returnsCursorStream(call *ast.Node, context *rule.Context) bool {
	body := streamFactoryBody(call, context)
	if len(body) != 3 || !ast.IsVariableStatement(body[0]) || !ast.IsFunctionDeclaration(body[1]) || !ast.IsReturnStatement(body[2]) {
		return false
	}
	declarations := body[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !coresyntaxast.IsConstDeclaration(declarations[0]) || !ast.IsIdentifier(declarations[0].Name()) {
		return false
	}
	generator := body[1]
	source := body[2].Expression()
	if source == nil || !ast.IsCallExpression(source) || len(source.Arguments()) != 1 ||
		!ast.IsPropertyAccessExpression(source.Expression()) || source.Expression().Name().Text() != "from" ||
		!streamModules[streamMemberModule(source.Expression().Expression(), "Readable", context)] {
		return false
	}
	input := source.Arguments()[0]
	if !ast.IsCallExpression(input) || !ast.IsIdentifier(input.Expression()) || len(input.Arguments()) != 0 ||
		calledFunction(input, context.Checker) != generator || !readsCursorDirectly(generator, declarations[0], context) {
		return false
	}
	cursor := declarations[0].Initializer()
	return opensQueryCursor(cursor, context) && !cursorMayHandleError(call, context) &&
		!streamFactoryMayDiffer(call, context) && !streamFactoryMayDiffer(cursor, context)
}

// Unknown event names cannot prove an unhandled cursor error.
func mayListenFor(call *ast.Node, event string, context *rule.Context) bool {
	if !isMethodCall(call, errorListenerMethods) || len(call.Arguments()) < 2 {
		return false
	}
	name := sharedmisc.UnwrapExpression(call.Arguments()[0])
	if ast.IsIdentifier(name) {
		name = sharedmisc.UnwrapExpression(sharedmisc.ConstInitializer(name, context.Checker))
	}
	return name == nil || !ast.IsStringLiteralLike(name) || name.Text() == event
}

func cursorMayHandleError(source *ast.Node, context *rule.Context) bool {
	for {
		if listener := chainedMethodCall(source, errorListenerMethods); listener != nil {
			if mayListenFor(listener, "error", context) {
				return true
			}
			source = listener
		} else if next := chainedMethodCall(source, chainedStreamMethods); next != nil {
			source = next
		} else {
			break
		}
	}
	// The destination receives the source synchronously via its pipe event.
	pipe := chainedMethodCall(source, pipeMethod)
	if pipe == nil || len(pipe.Arguments()) == 0 || !ast.IsExpressionStatement(pipe.Parent) || !ast.IsBlock(pipe.Parent.Parent) {
		return false
	}
	steps := tsx.Statements(pipe.Parent.Parent)
	index := slices.Index(steps, pipe.Parent)
	if index < 1 || !ast.IsExpressionStatement(steps[index-1]) {
		return false
	}
	listener := steps[index-1].Expression()
	if !mayListenFor(listener, "pipe", context) ||
		!collections.SameBinding(streamMethodReceiver(listener), pipe.Arguments()[0], context.Checker) {
		return false
	}
	return listensToPipedSource(listener.Arguments()[1], context)
}

func listensToPipedSource(callback *ast.Node, context *rule.Context) bool {
	if (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) || coresyntaxast.IsGeneratorFunction(callback) {
		return false
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) == 0 || parameters[0].AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	listener := callback.Body()
	if ast.IsBlock(listener) {
		steps := tsx.Statements(listener)
		if len(steps) != 1 || !ast.IsExpressionStatement(steps[0]) {
			return false
		}
		listener = steps[0].Expression()
	}
	return mayListenFor(listener, "error", context) &&
		collections.SameBinding(streamMethodReceiver(listener), parameters[0].Name(), context.Checker)
}

func streamMemberModule(name *ast.Node, member string, context *rule.Context) string {
	if !ast.IsIdentifier(name) {
		return ""
	}
	binding := coresyntaxast.ResolveImportedBinding(name, context.Checker, nil)
	if binding == nil || binding.Exported == nil || *binding.Exported != member {
		return ""
	}
	return binding.Module
}

func readsCursorDirectly(generator, cursor *ast.Node, context *rule.Context) bool {
	if !isAsync(generator) || !coresyntaxast.IsGeneratorFunction(generator) || generator.Body() == nil || len(tsx.Parameters(generator)) != 0 {
		return false
	}
	body := tsx.Statements(generator.Body())
	// A constant header cannot intercept or skip the subsequent cursor read.
	if len(body) == 2 && ast.IsExpressionStatement(body[0]) {
		header := body[0].Expression()
		if ast.IsYieldExpression(header) && header.Expression() != nil && ast.IsStringLiteralLike(header.Expression()) {
			body = body[1:]
		}
	}
	if len(body) != 1 || !ast.IsForOfStatement(body[0]) {
		return false
	}
	loop := body[0].AsForInOrOfStatement()
	if loop.AwaitModifier == nil || !ast.IsIdentifier(loop.Expression) {
		return false
	}
	binding := context.Checker.GetSymbolAtLocation(loop.Expression)
	return binding != nil && binding.ValueDeclaration == cursor
}

func streamFactoryBody(call *ast.Node, context *rule.Context) []*ast.Node {
	if call == nil || !ast.IsCallExpression(call) || ast.IsOptionalChain(call) {
		return nil
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return nil
	}
	factory := signature.Declaration()
	if (!ast.IsMethodDeclaration(factory) && !ast.IsFunctionDeclaration(factory)) ||
		factory.Body() == nil || isAsync(factory) || coresyntaxast.IsGeneratorFunction(factory) {
		return nil
	}
	// A callback typed as Service["read"] borrows the signature, not the body.
	callee := call.Expression()
	if !ast.IsIdentifier(callee) && !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	binding := perfanalysis.ResolvedSymbol(callee, context.Checker)
	if binding == nil || binding.ValueDeclaration != factory || factory.Name() == nil || !ast.IsIdentifier(factory.Name()) {
		return nil
	}
	if modifiers := factory.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if ast.IsDecorator(modifier) && !streamMetadataOnly(modifier.Expression(), context) {
				return nil
			}
		}
	}
	return tsx.Statements(factory.Body())
}

var streamWritesByFile = rule.NewKey[map[*ast.SourceFile][]*ast.Node](unitID + ".streamWrites")

// Index only assignment targets, including bracket writes whose names are not identifiers.
func streamWrites(source *ast.SourceFile, context *rule.Context) []*ast.Node {
	files := streamWritesByFile.InChecker(context.Checker, func() map[*ast.SourceFile][]*ast.Node {
		return map[*ast.SourceFile][]*ast.Node{}
	})
	if writes, known := files[source]; known {
		return writes
	}
	var writes []*ast.Node
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if (ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) && ast.IsAssignmentTarget(node) {
			writes = append(writes, node)
		}
	})
	files[source] = writes
	return writes
}

// Check receivers and direct writes only once both factories have the required shape.
func streamFactoryMayDiffer(call *ast.Node, context *rule.Context) bool {
	factory := perfanalysis.ResolvedSymbol(call.Expression(), context.Checker).ValueDeclaration
	var receiverBinding *ast.Node
	sources := []*ast.SourceFile{context.File, ast.GetSourceFileOfNode(call), ast.GetSourceFileOfNode(factory)}
	if ast.IsPropertyAccessExpression(call.Expression()) {
		var differs bool
		receiverBinding, sources, differs = inspectStreamReceiver(call.Expression().Expression(), factory, sources, context)
		if differs {
			return true
		}
	}
	for i, source := range sources {
		if slices.Contains(sources[:i], source) {
			continue
		}
		for _, target := range streamWrites(source, context) {
			if writesStreamBinding(target, factory, context) || writesStreamBinding(target, receiverBinding, context) {
				return true
			}
		}
	}
	return false
}

func inspectStreamReceiver(expr, factory *ast.Node, sources []*ast.SourceFile, context *rule.Context) (*ast.Node, []*ast.SourceFile, bool) {
	receiver := perfanalysis.ResolvedSymbol(expr, context.Checker)
	if receiver == nil {
		return nil, sources, false
	}
	// A getter can supply an overriding implementation without a write.
	if slices.ContainsFunc(receiver.Declarations, func(declaration *ast.Node) bool {
		return declaration.Kind == ast.KindGetAccessor
	}) {
		return nil, sources, true
	}
	if receiver.ValueDeclaration == nil {
		return nil, sources, false
	}
	declaration := receiver.ValueDeclaration
	sources = append(sources, ast.GetSourceFileOfNode(declaration))
	if !ast.IsPropertyDeclaration(declaration) && !ast.IsVariableDeclaration(declaration) && declaration.Kind != ast.KindParameter {
		return nil, sources, false
	}
	if !ast.IsIdentifier(declaration.Name()) || overridesStreamFactory(declaration, factory, context) {
		return nil, sources, true
	}
	return declaration, sources, false
}

// A declared base type or cast can hide a concrete override.
func overridesStreamFactory(receiver, factory *ast.Node, context *rule.Context) bool {
	initial := sharedmisc.UnwrapExpression(receiver.Initializer())
	if initial == nil {
		return false
	}
	member := context.Checker.GetPropertyOfType(context.Checker.GetTypeAtLocation(initial), factory.Name().Text())
	return member == nil || !slices.Contains(member.Declarations, factory)
}

// An inherited receiver can instantiate a fresh symbol for the same method.
func writesStreamBinding(target, binding *ast.Node, context *rule.Context) bool {
	if binding == nil {
		return false
	}
	name := binding.Name().Text()
	if ast.IsIdentifier(target) {
		return target.Text() == name && slices.Contains(perfanalysis.SymbolDeclarations(target, context.Checker), binding)
	}
	if key, known := coresyntaxast.StaticMemberName(target); known && key != name {
		return false
	}
	if ast.IsPropertyAccessExpression(target) {
		return slices.Contains(perfanalysis.SymbolDeclarations(target, context.Checker), binding)
	}
	receiver := context.Checker.GetTypeAtLocation(target.Expression())
	property := context.Checker.GetPropertyOfType(receiver, name)
	return property != nil && slices.Contains(property.Declarations, binding)
}

// Other method decorators can replace the implementation or handle its errors.
func streamMetadataOnly(expression *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(expression) || !ast.IsIdentifier(expression.Expression()) {
		return false
	}
	symbol := perfanalysis.ResolvedSymbol(expression.Expression(), context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	factory := symbol.ValueDeclaration.Initializer()
	if factory == nil || !ast.IsArrowFunction(factory) || !coresyntaxast.IsConstDeclaration(symbol.ValueDeclaration) {
		return false
	}
	body := factory.Body()
	return ast.IsCallExpression(body) && streamMemberModule(body.Expression(), "SetMetadata", context) == "@nestjs/common"
}

func opensQueryCursor(call *ast.Node, context *rule.Context) bool {
	body := streamFactoryBody(call, context)
	if len(body) != 1 || !ast.IsReturnStatement(body[0]) {
		return false
	}
	query := body[0].Expression()
	if query == nil || !ast.IsCallExpression(query) || !ast.IsPropertyAccessExpression(query.Expression()) ||
		query.Expression().Name().Text() != "stream" {
		return false
	}
	for step := query.Expression().Expression(); ast.IsCallExpression(step) && ast.IsPropertyAccessExpression(step.Expression()); {
		method := step.Expression()
		switch method.Name().Text() {
		case "selectFrom":
			return isPackageType(context, method.Expression(), []string{"kysely"}, []string{"Kysely"})
		case "select", "selectAll", "where", "orderBy":
			step = method.Expression()
		default:
			return false
		}
	}
	return false
}
