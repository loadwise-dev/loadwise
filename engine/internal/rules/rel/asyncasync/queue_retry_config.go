package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// retryBackoffRuleID has the same name and value.
const ruleID = "retry-without-backoff"

var bullPackages = []string{"bullmq", "bull", "@types/bull"}
var legacyBullPackages = []string{"bull", "@types/bull"}
var beeQueuePackages = []string{"bee-queue", "@types/bee-queue"}
var pgBossPackages = []string{"pg-boss"}

// verdict is how a finding is reported: by default, or contextual with a reason ("" for none).
type verdict struct {
	contextualReason string
}

const queueDefaultsReason = "The Queue's `defaultJobOptions` may set `backoff`, and its construction is not visible here or the binding may be reassigned."
const pgBossDefaultsReason = "A job without `retryDelay` takes it from the queue (`createQueue`) or constructor options, which may set a delay."

// queueConfigDetails marks these findings so the retry-loop fix, which adds a wait in a catch block, skips them.
func queueConfigDetails() *rule.Object {
	return rule.NewObject().Set("queueRetryConfig", true)
}

// The visible options object: a literal with no spread and no dynamic computed key, so every key
// is known.
func optionsLiteral(options *ast.Node) *ast.Node {
	if options == nil {
		return nil
	}
	literal := skipOuterExpressions(options)
	if literal.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	for _, property := range literal.Properties() {
		if property.Kind == ast.KindSpreadAssignment {
			return nil
		}
		if _, known := coresyntaxast.StaticPropertyName(property.Name(), nil); !known {
			return nil
		}
	}
	return literal
}

func optionValue(options *ast.Node, name string) *ast.Node {
	// A computed literal key can repeat an earlier property. JavaScript uses the last value.
	properties := options.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if propertyName, known := coresyntaxast.StaticPropertyName(property.Name(), nil); !known || propertyName != name {
			continue
		}
		if property.Kind == ast.KindPropertyAssignment {
			return tsx.Unreparse(property.Initializer())
		}
		// A shorthand `{ attempts }` or a method still names the option, so it counts as set.
		if property.Kind == ast.KindShorthandPropertyAssignment {
			return property.Name()
		}
		return options
	}
	return nil
}

func numberAtLeast(expression *ast.Node, minimum float64, context *rule.Context) bool {
	typ := context.Checker.GetTypeAtLocation(expression)
	if !typ.IsNumberLiteral() {
		return false
	}
	value, isNumber := typ.AsLiteralType().Value().(jsnum.Number)
	return isNumber && float64(value) >= minimum
}

func isStringType(typ *checker.Type) bool {
	members := []*checker.Type{typ}
	if typ.IsUnion() {
		members = typ.Types()
	}
	if len(members) == 0 {
		return false
	}
	for _, member := range members {
		if member.Flags()&checker.TypeFlagsStringLike == 0 {
			return false
		}
	}
	return true
}

// BullMQ `add(name, data, opts)`; bull also takes `add(data, opts)` with no name. A name typed as a
// union of string literals is still a name.
func bullAddOptions(call *ast.Node, receiver *ast.Node, context *rule.Context) *ast.Node {
	arguments := astkit.Arguments(call)
	if len(arguments) < 2 || arguments[0].Kind == ast.KindSpreadElement || arguments[1].Kind == ast.KindSpreadElement {
		return nil
	}
	if len(arguments) == 3 {
		return optionsLiteral(arguments[2])
	}
	if len(arguments) != 2 || !isPackageType(context, receiver, legacyBullPackages, []string{"Queue"}) ||
		isStringType(context.Checker.GetTypeAtLocation(arguments[0])) {
		return nil
	}
	return optionsLiteral(arguments[1])
}

// A `const` variable or a `readonly` property: its initializer is the queue it holds.
func isFixedBinding(declaration *ast.Node) bool {
	if declaration.Kind == ast.KindVariableDeclaration {
		return declaration.Parent.Flags&ast.NodeFlagsConst != 0
	}
	return tsx.HasModifier(declaration, ast.KindReadonlyKeyword)
}

// The `new Queue(...)` that initialises the variable or property `receiver` names.
func queueConstruction(receiver *ast.Node, context *rule.Context) *ast.Node {
	target := receiver
	if receiver.Kind == ast.KindPropertyAccessExpression {
		target = receiver.Name()
	}
	symbol := context.Checker.GetSymbolAtLocation(target)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration == nil || !(declaration.Kind == ast.KindVariableDeclaration || declaration.Kind == ast.KindPropertyDeclaration) {
		return nil
	}
	if !isFixedBinding(declaration) || declaration.Initializer() == nil {
		return nil
	}
	initializer := skipOuterExpressions(declaration.Initializer())
	if initializer.Kind == ast.KindNewExpression {
		return initializer
	}
	return nil
}

// Whether the Queue's defaultJobOptions leave backoff unset: `{}` when visibly so, a contextual
// reason when the construction is not visible, and false (undefined) when they set or may set it.
func queueDefaultsVerdict(receiver *ast.Node, context *rule.Context) (verdict, bool) {
	construction := queueConstruction(skipOuterExpressions(receiver), context)
	if construction == nil {
		return verdict{contextualReason: queueDefaultsReason}, true
	}
	arguments := astkit.Arguments(construction)
	for _, argument := range arguments {
		if argument.Kind == ast.KindSpreadElement {
			return verdict{}, false
		}
	}
	var options *ast.Node
	if len(arguments) > 2 {
		options = arguments[2]
	} else if len(arguments) > 1 {
		options = arguments[1]
	}
	// `new Queue(name)` and bull's `new Queue(name, redisUrl)` have no defaultJobOptions.
	if options == nil || ast.IsStringLiteralLike(options) {
		return verdict{}, true
	}
	literal := optionsLiteral(options)
	if literal == nil {
		return verdict{}, false
	}
	defaults := optionValue(literal, "defaultJobOptions")
	if defaults == nil {
		return verdict{}, true
	}
	defaultOptions := optionsLiteral(defaults)
	if defaultOptions != nil && optionValue(defaultOptions, "backoff") == nil {
		return verdict{}, true
	}
	return verdict{}, false
}

func checkBullAdd(call *ast.Node, callee *ast.Node, context *rule.Context) {
	if callee.Name().Text() != "add" || !isPackageType(context, expressionOf(callee), bullPackages, []string{"Queue"}) {
		return
	}
	options := bullAddOptions(call, expressionOf(callee), context)
	if options == nil || optionValue(options, "backoff") != nil {
		return
	}
	attempts := optionValue(options, "attempts")
	if attempts == nil || !numberAtLeast(attempts, 2, context) {
		return
	}
	queueVerdict, ok := queueDefaultsVerdict(expressionOf(callee), context)
	if !ok {
		return
	}
	context.Report(
		tsx.Parent(attempts),
		ruleID,
		"This job is retried as soon as it fails: BullMQ and bull wait 0 ms between attempts unless `backoff` is set. Add `backoff: { type: 'exponential', delay: 1000 }` next to `attempts`.",
		queueVerdict.contextualReason,
		queueConfigDetails(),
	)
}

// The method names of a call chain such as `queue.createJob(data).retries(3).save()`, from the
// outermost call down.
func chainOf(call *ast.Node) []string {
	top := call
	for {
		access := tsx.Parent(top)
		if access == nil || access.Kind != ast.KindPropertyAccessExpression {
			break
		}
		outer := tsx.Parent(access)
		if outer == nil || outer.Kind != ast.KindCallExpression || expressionOf(outer) != access {
			break
		}
		top = outer
	}
	var names []string
	current := top
	for current.Kind == ast.KindCallExpression && expressionOf(current).Kind == ast.KindPropertyAccessExpression {
		names = append(names, expressionOf(current).Name().Text())
		current = expressionOf(expressionOf(current))
	}
	return names
}

// bee-queue: `queue.createJob(data).retries(3).save()` with no `.backoff(...)`; its default
// strategy is 'immediate'. A job kept in a variable may get its backoff later, so only a chain that
// goes from createJob to save is checked.
func checkBeeQueueRetries(call *ast.Node, callee *ast.Node, context *rule.Context) {
	count := argumentAt(call, 0)
	if callee.Name().Text() != "retries" || count == nil || !numberAtLeast(count, 1, context) {
		return
	}
	if !isPackageType(context, expressionOf(callee), beeQueuePackages, []string{"Job"}) {
		return
	}
	names := chainOf(call)
	if len(names) == 0 || names[0] != "save" || names[len(names)-1] != "createJob" {
		return
	}
	for _, name := range names {
		if name == "backoff" {
			return
		}
	}
	context.Report(
		callee.Name(),
		ruleID,
		"This job is retried as soon as it fails: bee-queue's default backoff strategy is 'immediate'. Chain `.backoff('exponential', 1000)` before `.save()`.",
		"",
		queueConfigDetails(),
	)
}

// pg-boss: `boss.send(name, data, { retryLimit })` with no `retryDelay` and no `retryBackoff`.
func checkPgBossSend(call *ast.Node, callee *ast.Node, context *rule.Context) {
	if callee.Name().Text() != "send" || !isPackageType(context, expressionOf(callee), pgBossPackages, []string{"PgBoss"}) {
		return
	}
	options := optionsLiteral(argumentAt(call, 2))
	if options == nil || optionValue(options, "retryDelay") != nil {
		return
	}
	retryBackoff := optionValue(options, "retryBackoff")
	if retryBackoff != nil && skipOuterExpressions(retryBackoff).Kind != ast.KindFalseKeyword {
		return
	}
	retryLimit := optionValue(options, "retryLimit")
	if retryLimit == nil || !numberAtLeast(retryLimit, 1, context) {
		return
	}
	context.Report(
		tsx.Parent(retryLimit),
		ruleID,
		"This job is retried as soon as it fails: pg-boss waits 0 seconds between retries unless `retryDelay` or `retryBackoff` is set. Add `retryBackoff: true` with a `retryDelay`.",
		pgBossDefaultsReason,
		queueConfigDetails(),
	)
}

func checkQueueRetryConfig(call *ast.Node, context *rule.Context) {
	callee := skipOuterExpressions(expressionOf(call))
	if callee.Kind != ast.KindPropertyAccessExpression {
		return
	}
	checkBullAdd(call, callee, context)
	checkBeeQueueRetries(call, callee, context)
	checkPgBossSend(call, callee, context)
}
