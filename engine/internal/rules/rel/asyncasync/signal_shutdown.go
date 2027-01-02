package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Signal listeners run before exit. A failed shutdown hook can reject close()
// and skip the rest of the listener, including an explicit exit.
func unguardedSignalShutdown(registration, callback *ast.Node, context *rule.Context) bool {
	callee := skipOuterExpressions(expressionOf(registration))
	if !ast.IsPropertyAccessExpression(callee) || !coresyntaxast.IsUnshadowedGlobal(expressionOf(callee), "process", context.Checker) {
		return false
	}
	event := argumentAt(registration, 0)
	if !ast.IsStringLiteralLike(event) || !ast.IsBlock(callback.Body()) {
		return false
	}
	switch event.Text() {
	case "SIGTERM", "SIGINT", "SIGHUP", "SIGQUIT":
	default:
		return false
	}
	exitsProcess := func(call *ast.Node) bool {
		target := skipOuterExpressions(expressionOf(call))
		name, _ := coresyntaxast.StaticMemberName(target)
		return name == "exit" && coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(expressionOf(target)), "process", context.Checker)
	}
	for _, statement := range tsx.Statements(callback.Body()) {
		if alwaysLeaves(statement) || containsCall(statement, exitsProcess) {
			return false
		}
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		value := skipOuterExpressions(expressionOf(statement))
		if ast.IsAwaitExpression(value) && closesNestApplication(skipOuterExpressions(expressionOf(value)), context) {
			return true
		}
	}
	return false
}

func closesNestApplication(call *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(call) {
		return false
	}
	closeMethod := skipOuterExpressions(expressionOf(call))
	if !ast.IsPropertyAccessExpression(closeMethod) || closeMethod.Name().Text() != "close" {
		return false
	}
	app := expressionOf(closeMethod)
	if !ast.IsIdentifier(app) {
		return false
	}
	value := sharedmisc.ConstInitializer(app, context.Checker)
	if value == nil || !ast.IsAwaitExpression(value) || value.End() > app.Pos() || ast.GetSourceFileOfNode(value) != context.File {
		return false
	}
	creation := skipOuterExpressions(expressionOf(value))
	if !ast.IsCallExpression(creation) {
		return false
	}
	method := skipOuterExpressions(expressionOf(creation))
	if !ast.IsPropertyAccessExpression(method) {
		return false
	}
	switch method.Name().Text() {
	case "create", "createApplicationContext", "createMicroservice":
	default:
		return false
	}
	factory := coresyntaxast.ImportedMember(expressionOf(method), context.Checker)
	if factory == nil || factory.Module != "@nestjs/core" || factory.Exported == nil || *factory.Exported != "NestFactory" {
		return false
	}
	return !shutdownMethodReplaced(context.File, method.Name().Text())
}

// Without installed declarations both the application and its aliases can be
// any. Treat even a potential replacement in the same file as ambiguous.
func shutdownMethodReplaced(file *ast.SourceFile, factoryMethod string) bool {
	replaced := false
	relmisc.WalkNodes(file.AsNode(), func(node *ast.Node) bool {
		switch node.Kind {
		case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
			if ast.IsAssignmentTarget(node) || tsx.Parent(node).Kind == ast.KindDeleteExpression {
				name, known := coresyntaxast.StaticMemberName(node)
				replaced = !known || name == factoryMethod || name == "close" || emitterMethods[name]
			}
		case ast.KindCallExpression:
			callee := skipOuterExpressions(expressionOf(node))
			name, _ := coresyntaxast.StaticMemberName(callee)
			replaced = name == "assign" || name == "defineProperty" || name == "defineProperties" || name == "setPrototypeOf" ||
				(name == "set" && ast.IsIdentifier(expressionOf(callee)) && expressionOf(callee).Text() == "Reflect")
		}
		return replaced
	}, nil)
	return replaced
}
