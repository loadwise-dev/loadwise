// Port of lib/performance/query-loops/service-loop-injection.ts.
package servicecallsservice

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormormloop"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// `a ?? []` and `a || []` walk `a`; the fallback only keeps the loop valid.
func withoutFallback(expression *ast.Node) *ast.Node {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	isFallback := false
	if ast.IsBinaryExpression(value) {
		operator := value.AsBinaryExpression().OperatorToken.Kind
		isFallback = operator == ast.KindQuestionQuestionToken || operator == ast.KindBarBarToken
	}
	if !isFallback {
		return value
	}
	fallback := ast.SkipOuterExpressions(value.AsBinaryExpression().Right, ast.OEKAll)
	if ast.IsArrayLiteralExpression(fallback) && len(fallback.Elements()) == 0 {
		return withoutFallback(value.AsBinaryExpression().Left)
	}
	return value
}

func chainRoot(expression *ast.Node) *ast.Node {
	current := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current) || ast.IsNonNullExpression(current) {
		current = ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
	}
	return current
}

// `this.dependency.stores`: the first property read from `this` is a constructor-injected
// dependency.
func isInjectedDependencyMember(collection *ast.Node, typeChecker *checker.Checker, reducer bool) bool {
	input := withoutFallback(collection)
	current := input
	var field *ast.Node
	for ast.IsPropertyAccessExpression(current) {
		field = current
		current = ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
	}
	if field == nil || current.Kind != ast.KindThisKeyword {
		return false
	}
	var declaration *ast.Node
	if symbol := perfanalysis.ResolvedSymbol(field.Name(), typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsParameterDeclaration(declaration) || !ast.IsConstructorDeclaration(tsx.Parent(declaration)) {
		return false
	}
	// A dependency can expose a different list of records on every read. Only exempt a
	// reducer walking the readonly collection passed directly to the constructor.
	if !reducer {
		return true
	}
	if field != input {
		return false
	}
	if modifiers := declaration.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindReadonlyKeyword {
				return true
			}
		}
	}
	return false
}

// A reducer's first parameter is the accumulator, which may come from a different source.
func reducerCallback(owner model.RepeatOwner) *ast.Node {
	if ast.IsArrowFunction(owner) || ast.IsFunctionExpression(owner) {
		call := tsx.Parent(sharedmisc.OutermostExpression(owner))
		if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
			method := tsx.Unreparse(call.Expression()).Name().Text()
			if method == "reduce" || method == "reduceRight" {
				return owner
			}
		}
	}
	return nil
}

// Walking the handful of clients or stores a service was constructed with and calling each one is
// not a per-record loop: the number of iterations is fixed by how the application is wired, not by
// the data.
func CallsInjectedInstance(node *ast.Node, owner model.RepeatOwner, checker *checker.Checker) bool {
	collection := ormormloop.IteratedCollection(owner)
	reducer := reducerCallback(owner)
	var element *ast.Node
	if reducer != nil {
		if parameters := tsx.Parameters(reducer); len(parameters) > 1 {
			element = parameters[1].Name()
		}
	} else {
		element = collections.ElementBinding(owner)
	}
	callee := tsx.Unreparse(node.Expression())
	if collection == nil || element == nil || !ast.IsIdentifier(element) || !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	var receiver *ast.Node
	if reducer != nil {
		receiver = ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	} else {
		receiver = chainRoot(callee.Expression())
	}
	if !ast.IsIdentifier(receiver) ||
		receiver.Text() != element.Text() ||
		!isInjectedDependencyMember(collection, checker, reducer != nil) {
		return false
	}
	binding := checker.GetSymbolAtLocation(receiver)
	return binding != nil &&
		binding.ValueDeclaration == tsx.Parent(element) &&
		!collections.WrittenBindings(owner, checker).Reassigned.Has(binding)
}
