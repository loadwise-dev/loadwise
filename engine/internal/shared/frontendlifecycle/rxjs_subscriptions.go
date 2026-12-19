// Port of lib/performance/frontend/rxjs-subscriptions.ts.
package frontendlifecycle

// RxJS subscription lifetimes: whether a `.subscribe()` source ends on its own (HttpClient, `take`,
// `takeUntil`) or keeps emitting until unsubscribed, for angular-subscribe-without-cleanup.

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
)

// Never mutated after initialisation.
var rxjsOperatorModules = []string{"rxjs", "rxjs/operators", "@angular/core/rxjs-interop"}

var endlessRxjsCreators = jskit.NewSet("interval", "fromEvent", "fromEventPattern")
var completingOperators = jskit.NewSet(
	"takeUntil",
	"takeUntilDestroyed",
	"take",
	"takeWhile",
	"first",
	"single",
	"elementAt",
)
var flatteningOperators = jskit.NewSet(
	"concatAll",
	"concatMap",
	"concatMapTo",
	"exhaust",
	"exhaustAll",
	"exhaustMap",
	"mergeAll",
	"mergeMap",
	"mergeMapTo",
	"switchAll",
	"switchMap",
	"switchMapTo",
)
var endlessPackages = []string{"@ngrx/store", "@angular/forms"}
var completingPackages = []string{"@angular/common"}

// SubscriptionKind is the TS type SubscriptionKind.
type SubscriptionKind string

const (
	SubscriptionKindEndless SubscriptionKind = "endless"
	SubscriptionKindUnknown SubscriptionKind = "unknown"
	// subscriptionKindCompleting is the 'completing' member of classifySource's result type.
	subscriptionKindCompleting SubscriptionKind = "completing"
)

type operatorEffect string

const (
	operatorEffectComplete operatorEffect = "complete"
	operatorEffectFlatten  operatorEffect = "flatten"
)

// declaredInPackage is `declaredInPackage(node, checker, packages)` of schema/ts-helpers.ts. The TS reads project files
// through the module-level file system; the Go function reads through the job file system of the checker's program.
func declaredInPackage(node *ast.Node, checkerAdapter *checker.Checker, packages []string) bool {
	return perfanalysis.DeclaredInPackage(rule.ProgramOfChecker(checkerAdapter).FS, node, checkerAdapter, packages)
}

// Keep the lifetime effects in pipeline order, including across separate pipe() calls.
func unwrapPipes(expression *ast.Node, checkerAdapter *checker.Checker, teardown *AngularTeardown) (*ast.Node, []operatorEffect) {
	var effects []operatorEffect
	source := callsyntax.SkipOuterExpressions(expression)
	for ast.IsCallExpression(source) && ast.IsPropertyAccessExpression(source.Expression()) {
		method := source.Expression().Name().Text()
		if method == "pipe" {
			effects = append(operatorEffects(source.Arguments(), checkerAdapter, teardown), effects...)
		} else if method != "asObservable" {
			break
		}
		source = callsyntax.SkipOuterExpressions(source.Expression().Expression())
	}
	return source, effects
}

func operatorEffects(pipeArguments []*ast.Node, checkerAdapter *checker.Checker, teardown *AngularTeardown) []operatorEffect {
	var effects []operatorEffect
	for _, argument := range pipeArguments {
		operator := callsyntax.SkipOuterExpressions(argument)
		if !ast.IsCallExpression(operator) {
			continue
		}
		name, ok := collections.ImportedName(operator.Expression(), checkerAdapter, rxjsOperatorModules)
		if !ok || name == "" {
			continue
		}
		operatorArguments := operator.Arguments()
		var firstArgument *ast.Node
		if len(operatorArguments) > 0 {
			firstArgument = operatorArguments[0]
		}
		if name == "takeUntil" && teardown != nil {
			notifier, notifierOk := ThisField(firstArgument)
			if notifierOk && notifier != "" && teardown.OwnedNotifiers.Has(notifier) && !teardown.Notifiers.Has(notifier) {
				continue
			}
		}
		// RxJS implements a nonpositive takeLast count as an immediately completing stream.
		if completingOperators.Has(name) || (name == "takeLast" && isNonpositiveCount(firstArgument)) {
			effects = append(effects, operatorEffectComplete)
		} else if flatteningOperators.Has(name) && !hasFiniteInnerStream(name, operator, checkerAdapter) {
			effects = append(effects, operatorEffectFlatten)
		}
	}
	return effects
}

func hasFiniteInnerStream(name string, operator *ast.Node, checkerAdapter *checker.Checker) bool {
	operatorArguments := operator.Arguments()
	if len(operatorArguments) == 0 {
		return false
	}
	argument := callsyntax.SkipOuterExpressions(operatorArguments[0])
	if strings.HasSuffix(name, "MapTo") {
		return isFiniteRxjsSource(argument, checkerAdapter)
	}
	if !strings.HasSuffix(name, "Map") || (!ast.IsArrowFunction(argument) && !ast.IsFunctionExpression(argument)) {
		return false
	}
	returned := ReturnedExpressions(argument)
	if len(returned) == 0 {
		return false
	}
	for _, value := range returned {
		if !isFiniteRxjsSource(value, checkerAdapter) {
			return false
		}
	}
	return true
}

func isFiniteRxjsSource(value *ast.Node, checkerAdapter *checker.Checker) bool {
	if ast.IsCallExpression(value) {
		name, ok := collections.ImportedName(value.Expression(), checkerAdapter, []string{"rxjs"})
		return ok && name == "of"
	}
	name, ok := collections.ImportedName(value, checkerAdapter, []string{"rxjs"})
	return ok && name == "EMPTY"
}

func isNonpositiveCount(argument *ast.Node) bool {
	if argument == nil {
		return false
	}
	count := callsyntax.SkipOuterExpressions(argument)
	if ast.IsNumericLiteral(count) {
		value, ok := jskit.ToNumber(count.Text())
		return ok && value == 0
	}
	return ast.IsPrefixUnaryExpression(count) &&
		count.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
		ast.IsNumericLiteral(count.AsPrefixUnaryExpression().Operand)
}

func isRxjsSubject(source *ast.Node, checkerAdapter *checker.Checker) bool {
	sourceType := checkerAdapter.GetTypeAtLocation(source)
	if sourceType == nil {
		return false
	}
	symbol := sourceType.Symbol()
	if symbol == nil || !strings.HasSuffix(symbol.Name, "Subject") {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if packageName, ok := perfanalysis.PackageOf(declaration); !ok || packageName != "rxjs" {
			return false
		}
	}
	return true
}

func isEndlessCreator(callee *ast.Node, checkerAdapter *checker.Checker) bool {
	name, ok := collections.ImportedName(callee, checkerAdapter, []string{"rxjs"})
	return ok && endlessRxjsCreators.Has(name)
}

// 'completing' sources finish after one response (HttpClient); 'endless' ones keep emitting until
// unsubscribed.
func classifySource(source *ast.Node, checkerAdapter *checker.Checker) SubscriptionKind {
	if ast.IsCallExpression(source) {
		if isEndlessCreator(source.Expression(), checkerAdapter) {
			return SubscriptionKindEndless
		}
		if declaredInPackage(source.Expression(), checkerAdapter, completingPackages) {
			return subscriptionKindCompleting
		}
		if declaredInPackage(source.Expression(), checkerAdapter, endlessPackages) {
			return SubscriptionKindEndless
		}
		return SubscriptionKindUnknown
	}
	if isRxjsSubject(source, checkerAdapter) || declaredInPackage(source, checkerAdapter, endlessPackages) {
		return SubscriptionKindEndless
	}
	return SubscriptionKindUnknown
}

// ok == false: not an RxJS subscription, or one that ends on its own. Otherwise 'endless' or
// 'unknown'.
func UnmanagedSubscription(call *ast.Node, checkerAdapter *checker.Checker, teardown *AngularTeardown) (SubscriptionKind, bool) {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "subscribe" {
		return "", false
	}
	if !declaredInPackage(callee, checkerAdapter, []string{"rxjs"}) {
		return "", false
	}
	source, effects := unwrapPipes(callee.Expression(), checkerAdapter, teardown)
	kind := classifySource(source, checkerAdapter)
	for _, effect := range effects {
		if effect == operatorEffectComplete {
			kind = subscriptionKindCompleting
		} else if kind == subscriptionKindCompleting {
			// Completing the outer stream can leave an active inner subscription.
			kind = SubscriptionKindUnknown
		}
	}
	if kind == subscriptionKindCompleting {
		return "", false
	}
	return kind, true
}

// The expressions a callback returns, which are the list items it renders.
func ReturnedExpressions(callback *ast.Node) []*ast.Node {
	if !ast.IsBlock(callback.Body()) {
		return []*ast.Node{callsyntax.SkipOuterExpressions(callback.Body())}
	}
	returned := []*ast.Node{}
	collections.WalkSkippingFunctions(callback.Body(), func(node *ast.Node) {
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			returned = append(returned, callsyntax.SkipOuterExpressions(node.Expression()))
		}
	})
	return returned
}
