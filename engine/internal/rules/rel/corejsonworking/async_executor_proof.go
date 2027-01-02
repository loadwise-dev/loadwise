package corejsonworking

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	failureValueType = jsre.MustCompile(`(?:Either|Result)\b`, "")
	teardownNames    = jsre.MustCompile(`^(?:close|disconnect|destroy|end|quit)$`, "")
)

// declaredOutsideProjectCode is a call into a dependency or a type-only contract. Such a callee does I/O out of reach
// of this scan and nothing here shows it catches its own failures, unlike a project function, which may turn every
// failure into a value.
func declaredOutsideProjectCode(call *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	callee := unwrapped(call.Expression())
	if recoversFromRejection(call) {
		return false
	}
	// `request.call(this, options)` runs `request`, not the library's `call`.
	if ast.IsPropertyAccessExpression(callee) && (callee.Name().Text() == "call" || callee.Name().Text() == "apply") {
		callee = callee.Expression()
		signatures := typeChecker.GetCallSignatures(typeChecker.GetTypeAtLocation(callee))
		return len(signatures) > 0 && bodyless(signatures[0].Declaration())
	}
	// A dependency that is not installed leaves its members untyped.
	if typeChecker.GetTypeAtLocation(callee).Flags()&checker.TypeFlagsAny != 0 {
		return packageOrigin{context: context}.comesFromPackage(callee, 0)
	}
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return false
	}
	declaration := signature.Declaration()
	// A promise's own methods say nothing about what rejects, and a contract that returns failures does not reject.
	return bodyless(declaration) && !returnsFailureValue(declaration) &&
		!rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration))
}

// recoversFromRejection reports a chain such as `load().catch(() => null).then(parse)`, whose handler receives the
// failure before the await does.
func recoversFromRejection(chain *ast.Node) bool {
	for ast.IsCallExpression(chain) {
		callee := unwrapped(chain.Expression())
		var handler *ast.Node
		switch method, _ := coresyntaxast.StaticMemberName(callee); method {
		case "catch":
			handler = astkit.Argument(chain, 0)
		case "then":
			handler = astkit.Argument(chain, 1)
		case "finally":
		default:
			return false
		}
		if handler != nil && !passesFailureOn(handler) {
			return true
		}
		chain = unwrapped(callee.Expression())
	}
	return false
}

// passesFailureOn is an absent handler, written `null` or `undefined`, or one that ends by throwing.
func passesFailureOn(handler *ast.Node) bool {
	handler = unwrapped(handler)
	if handler.Kind == ast.KindNullKeyword || (ast.IsIdentifier(handler) && handler.Text() == "undefined") {
		return true
	}
	if (!ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler)) || !ast.IsBlock(handler.Body()) {
		return false
	}
	statements := tsx.Statements(handler.Body())
	return len(statements) > 0 && ast.IsThrowStatement(statements[len(statements)-1])
}

func returnsFailureValue(declaration *ast.Node) bool {
	if !ast.IsFunctionLike(declaration) || declaration.Type() == nil {
		return false
	}
	file := ast.GetSourceFileOfNode(declaration)
	return failureValueType.Test(tsx.Text(file, declaration.Type()))
}

func bodyless(declaration *ast.Node) bool {
	return declaration != nil && (!ast.IsFunctionLike(declaration) || declaration.Body() == nil)
}

// isTeardown is a call that releases a resource; such a call settles rather than rejects in practice.
func isTeardown(call *ast.Node) bool {
	callee := unwrapped(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && teardownNames.Test(callee.Name().Text())
}

// mayBePromise rules out an await that cannot reject: a value whose type has no `then`, or a project function that is
// synchronous and hands nothing back, whatever type it was declared with.
func mayBePromise(call *ast.Node, context *rule.Context) bool {
	typ := context.Checker.GetTypeAtLocation(call)
	if typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) == 0 && !slices.ContainsFunc(typ.Distributed(), func(member *checker.Type) bool {
		return context.Checker.GetPropertyOfType(member, "then") != nil
	}) {
		return false
	}
	function := projectFunction(unwrapped(call.Expression()), context)
	return function == nil || coresyntaxast.IsAsyncFunction(function) || !ast.IsBlock(function.Body()) || returnsValue(function.Body())
}

// projectFunction is the body the callee names in the project, or nil.
func projectFunction(callee *ast.Node, context *rule.Context) *ast.Node {
	if ast.IsPropertyAccessExpression(callee) {
		callee = callee.Name()
	}
	symbol := context.Checker.GetSymbolAtLocation(callee)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	function := symbol.ValueDeclaration
	if (ast.IsVariableDeclaration(function) || ast.IsPropertyAssignment(function)) && function.Initializer() != nil {
		function = unwrapped(function.Initializer())
	}
	// React's useCallback hands back the function it is given.
	if ast.IsCallExpression(function) && len(function.Arguments()) > 0 {
		if hook, imported := collections.ImportedName(function.Expression(), context.Checker, collections.REACT_MODULES); imported && hook == "useCallback" {
			function = unwrapped(function.Arguments()[0])
		}
	}
	if !ast.IsFunctionLike(function) || function.Body() == nil {
		return nil
	}
	return function
}

func returnsValue(node *ast.Node) bool {
	if ast.IsReturnStatement(node) {
		return node.Expression() != nil
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return !ast.IsFunctionLike(child) && returnsValue(child)
	})
}

// guardedByCatch is a node whose failure a try inside the executor receives.
func guardedByCatch(node, executor *ast.Node) bool {
	for current := node; current != executor; current = tsx.Parent(current) {
		parent := tsx.Parent(current)
		if ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == current && parent.AsTryStatement().CatchClause != nil {
			return true
		}
	}
	return false
}

// awaitsUnguardedLibraryCall proves that the executor can reject before anything settles its promise.
func awaitsUnguardedLibraryCall(executor *ast.Node, pendingEnd int, context *rule.Context) bool {
	typeChecker := context.Checker
	found := false
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if found || node.Pos() >= pendingEnd || (node != executor && ast.IsFunctionLike(node)) {
			return found
		}
		if ast.IsAwaitExpression(node) && !relcore.AwaitsPlainDelay(node, typeChecker) && !guardedByCatch(node, executor) {
			awaited := unwrapped(node.Expression())
			found = ast.IsCallExpression(awaited) && !isTeardown(awaited) && declaredOutsideProjectCode(awaited, context) &&
				mayBePromise(awaited, context)
		}
		if !found {
			node.ForEachChild(visit)
		}
		return found
	}
	visit(executor)
	return found
}
