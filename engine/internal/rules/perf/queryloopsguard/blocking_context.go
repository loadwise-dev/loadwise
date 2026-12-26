package queryloopsguard

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func blockingImpact(operation, cost string) string {
	if operation == "genSaltSync" {
		return "performs synchronous setup on the event loop"
	}
	return "blocks the event loop for the whole hash (" + cost + "), stalling every other request"
}

// When setup and CPU work share a helper, report the CPU work at its caller.
func blockingOperation(first model.Reached[model.BlockingFact], summary *model.FunctionSummary) string {
	if first.Fact.Label == "genSaltSync" {
		for _, next := range summary.Blocking {
			if next.Fact.Kind == passwordHashKind && next.Fact.Label == "hashSync" &&
				next.Fact.File == first.Fact.File && slices.Equal(first.Via, next.Via) {
				return next.Fact.Label
			}
		}
	}
	return first.Fact.Label
}

// Summaries cover all inputs. The first helper in traversal order need not be
// the one this request calls, so point out a second CPU path when available.
func otherBlockingHelper(first model.Reached[model.BlockingFact], operation string, summary *model.FunctionSummary) *model.Reached[model.BlockingFact] {
	if operation == "genSaltSync" {
		return nil
	}
	for index, other := range summary.Blocking {
		if other.Fact.Kind != passwordHashKind || len(other.Via) == 0 || slices.Equal(first.Via, other.Via) {
			continue
		}
		if other.Fact.Label != operation && other.Fact.Label != "genSaltSync" {
			return &summary.Blocking[index]
		}
	}
	return nil
}

func blockingCallContext(call *ast.Node, typeChecker *checker.Checker, operation string) (invocation, impact, reason string) {
	const conditionalImpact = "can delay other work on the same event loop"
	parent := tsx.Parent(call)
	if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == call {
		binary := parent.AsBinaryExpression()
		switch binary.OperatorToken.Kind {
		case ast.KindQuestionQuestionEqualsToken:
			if initializesCapturedValue(call, binary.Left, typeChecker) {
				reason = "A returned method initializes a value shared across calls. Check how often the enclosing factory runs before treating this as per-request work."
			}
			return "runs only when the assignment target is null or undefined", conditionalImpact, reason
		case ast.KindQuestionQuestionToken:
			return "runs only when the fallback is needed", conditionalImpact, ""
		}
	}
	return "runs on a request path", blockingImpact(operation, bcryptCost), ""
}

// A local variable inside the method starts empty on every invocation. Require a single
// write to an outer binding, with a result that can be reused on subsequent calls.
func initializesCapturedValue(call, target *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(target) || len(tsx.Arguments(call)) != 0 {
		return false
	}
	owner := tsx.FindAncestor(call, ast.IsFunctionLike)
	if owner == nil || !ast.IsMethodDeclaration(owner) || !ast.IsObjectLiteralExpression(owner.Parent) ||
		!ast.IsReturnStatement(owner.Parent.Parent) || isRequestHandler(owner) || requestsources.EnclosingRequestHandler(call) != nil {
		return false
	}
	guarded := false
	for parent := call.Parent; parent != owner; parent = parent.Parent {
		if coresyntaxast.IsLoopStatement(parent) {
			return false
		}
		guarded = guarded || ast.IsIfStatement(parent)
	}
	if !guarded || typeChecker.GetTypeAtLocation(call).Flags()&checker.TypeFlagsStringLike == 0 {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(target)
	if symbol == nil || len(symbol.Declarations) != 1 || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	declaration := symbol.ValueDeclaration
	factory := tsx.FindAncestor(owner.Parent, ast.IsFunctionLike)
	if factory == nil || coresyntaxast.IsAsyncFunction(factory) || isRequestHandler(factory) || declaration.Initializer() != nil ||
		tsx.FindAncestor(declaration, ast.IsFunctionLike) != factory {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(declaration.Name(), factory, typeChecker) {
		if reference != target && ast.IsAssignmentTarget(reference) {
			return false
		}
	}
	return true
}
