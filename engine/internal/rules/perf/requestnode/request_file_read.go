package requestnode

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func readsFixedFile(call *ast.Node, typeChecker *checker.Checker) bool {
	args := tsx.Arguments(call)
	if len(args) != 1 || ast.IsOptionalChain(call) {
		return false
	}
	path := sharedmisc.UnwrapExpression(args[0])
	if ast.IsIdentifier(path) {
		path = sharedmisc.ConstInitializer(path, typeChecker)
	}
	if path == nil || !ast.IsCallExpression(path) || ast.IsOptionalChain(path) {
		return path != nil && ast.IsStringLiteralLike(path) && path.Text() != ""
	}
	method, ok := collections.ImportedName(blockingCallee(path), typeChecker, []string{"path", "node:path"})
	parts := tsx.Arguments(path)
	if !ok || (method != "join" && method != "resolve") || len(parts) < 2 || !fixedFileBase(parts[0], typeChecker) {
		return false
	}
	for _, part := range parts[1:] {
		if !ast.IsStringLiteralLike(part) || part.Text() == "" {
			return false
		}
	}
	return true
}

func fixedFileBase(base *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsStringLiteralLike(base) || coresyntaxast.IsUnshadowedGlobal(base, "__dirname", typeChecker) {
		return true
	}
	return ast.IsCallExpression(base) && !ast.IsOptionalChain(base) && len(tsx.Arguments(base)) == 0 &&
		ast.IsPropertyAccessExpression(base.Expression()) && base.Expression().Name().Text() == "cwd" &&
		coresyntaxast.IsUnshadowedGlobal(base.Expression().Expression(), "process", typeChecker)
}

// Calling or awaiting a generator creates an iterator without advancing it.
func insideGeneratorBody(call *ast.Node) bool {
	for child, parent := call, call.Parent; parent != nil; child, parent = parent, parent.Parent {
		if coresyntaxast.IsGeneratorFunction(parent) && parent.Body() == child {
			return true
		}
	}
	return false
}

// A handler's lexical scope includes callbacks it may never run and cache
// fills it skips on warm requests. An inline IIFE still runs at the call site.
func immediateFileStep(call, owner *ast.Node) bool {
	if owner == nil {
		return false
	}
	for child, parent := call, call.Parent; parent != nil; child, parent = parent, parent.Parent {
		if parent == owner {
			return true
		}
		if ast.IsBinaryExpression(parent) {
			binary := parent.AsBinaryExpression()
			if binary.Right == child && isMemoizingAssignment(binary.OperatorToken.Kind) {
				return false
			}
		}
		if ast.IsFunctionLike(parent) && !isImmediatelyInvoked(parent) {
			return false
		}
		if ast.IsPropertyDeclaration(parent) && parent.Initializer() == child && !ast.HasSyntacticModifier(parent, ast.ModifierFlagsStatic) {
			return false
		}
	}
	return false
}

func hasRequestFileCaller(call *ast.Node, context *rule.Context) bool {
	owner := nearestNamedFunction(call)
	if !immediateFileStep(call, owner) || requestsources.IsRequestHandler(owner) {
		return false
	}
	for _, caller := range CallersOf(context, owner) {
		if immediateFileStep(caller, requestsources.EnclosingRequestHandler(caller)) && !insideGeneratorBody(caller) {
			return true
		}
	}
	return false
}

// Reachability alone includes cache fills and startup work. Verify a direct,
// awaited chain from a handler down to the read, using the existing call index.
func awaitedRequestRead(call *ast.Node, context *rule.Context, remaining int) bool {
	owner := asyncOwner(call)
	if owner == nil || !directFileStep(call, owner) ||
		blockingContextForOwner(call, context, "fs", owner, remaining < maxCallHops) != "" {
		return false
	}
	if requestsources.IsRequestHandler(owner) {
		// Async helpers can forward a promise, but the handler must await it.
		return remaining == maxCallHops || ast.IsAwaitExpression(call.Parent)
	}
	if remaining == 0 {
		return false
	}
	for _, caller := range CallersOf(context, owner) {
		if !ast.IsAwaitExpression(caller.Parent) && !ast.IsReturnStatement(caller.Parent) && !returnsFromAsyncArrow(caller) {
			continue
		}
		if !ast.IsOptionalChain(caller) && !insideGeneratorBody(caller) && awaitedRequestRead(caller, context, remaining-1) {
			return true
		}
	}
	return false
}

func returnsFromAsyncArrow(call *ast.Node) bool {
	arrow := call.Parent
	if !ast.IsArrowFunction(arrow) || arrow.Body() != call || !coresyntaxast.IsAsyncFunction(arrow) {
		return false
	}
	binding := arrow.Parent
	return ast.IsVariableDeclaration(binding) && binding.Initializer() == arrow && coresyntaxast.IsConstDeclaration(binding)
}

// A return before this step may serve a cached result. Allow input checks
// that only throw, but no fallback expressions, branches or memoizing writes.
func directFileStep(call, owner *ast.Node) bool {
	value := call
	if ast.IsAwaitExpression(value.Parent) {
		value = value.Parent
	}
	body := owner.Body()
	if value == body {
		return true
	}
	statement := value.Parent
	if ast.IsVariableDeclaration(statement) && statement.Initializer() == value && coresyntaxast.IsConstDeclaration(statement) {
		statement = statement.Parent.Parent
	} else if !ast.IsReturnStatement(statement) {
		return false
	}
	if statement.Parent != body {
		return false
	}
	for _, previous := range tsx.Statements(body) {
		if previous == statement {
			return true
		}
		if !ast.IsVariableStatement(previous) && !ast.IsExpressionStatement(previous) && !throwsOnInvalidInput(previous) {
			return false
		}
	}
	return false
}

func throwsOnInvalidInput(statement *ast.Node) bool {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	then := statement.AsIfStatement().ThenStatement
	if ast.IsBlock(then) && len(tsx.Statements(then)) == 1 {
		then = tsx.Statements(then)[0]
	}
	return ast.IsThrowStatement(then)
}
