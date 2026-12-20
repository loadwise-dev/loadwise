package membership

import (
	"fmt"
	"regexp"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// TODO(R-perf-collections): checkRebuiltLookup (rebuild-lookup-in-loop) and checkFind (array-repeated-find) with the
// helpers only they use (objectIdPackages, objectIdTypes, smallConstantReason, childListReason, selectionReason,
// printableKeyFlags, keyBinding, objectIdProjection, findComparison, narrowsFindResult, findKeySides,
// printableKeyType, findProbes, findLookupFacts, findDetails, findReviewReason, confirmedFindDetails,
// isLocalStrategyRegistry, isRouteStrategyList) are not ported.

const membershipRuleID = "array-repeated-membership"

var databaseReadMethods = map[string]bool{
	"aggregate": true, "execute": true, "find": true, "findAll": true, "findAndCount": true, "findBy": true,
	"findMany": true, "getMany": true, "getRawMany": true, "query": true, "raw": true,
}
var requestPayloadNames = map[string]bool{"body": true, "query": true}
var parsingMethods = map[string]bool{"parse": true, "split": true}
var arrayDerivingMethods = map[string]bool{
	"concat": true, "filter": true, "flat": true, "flatMap": true, "map": true, "slice": true, "sort": true, "toSorted": true,
}

const unknownSizeReason = "array size unknown; review if it can hold more than a few dozen items"
const smallConfigListReason = "The receiver's name suggests a small configuration list; dismiss if it stays a handful of items."

var smallConfigListNames = map[string]bool{
	"filters": true, "options": true, "props": true, "columns": true, "fields": true, "roles": true,
	"permissions": true, "tabs": true, "steps": true,
}

const nullishFlags = checker.TypeFlagsNull | checker.TypeFlagsUndefined | checker.TypeFlagsVoid

// neverNaNFlags: values of these types are never NaN, so a Map index needs no NaN filter for them.
const neverNaNFlags = checker.TypeFlagsStringLike |
	checker.TypeFlagsBooleanLike |
	checker.TypeFlagsBigIntLike |
	checker.TypeFlagsNumberLiteral |
	checker.TypeFlagsESSymbolLike |
	checker.TypeFlagsNonPrimitive |
	checker.TypeFlagsObject |
	nullishFlags

// receiverName is receiverName; the second result is false where TypeScript returns undefined.
func receiverName(receiver *ast.Node) (string, bool) {
	target := callsyntax.SkipOuterExpressions(receiver)
	if target.Kind == ast.KindIdentifier {
		return target.Text(), true
	}
	if target.Kind == ast.KindPropertyAccessExpression {
		return target.Name().Text(), true
	}
	return "", false
}

var smallConfigSuffixPattern = regexp.MustCompile(
	`^(?:providers|origins|candidates|hosts)$|(?:Filters|Options|Props|Columns|Fields|Roles|Permissions|Tabs|Steps|Providers|Origins|Candidates|Hosts)$`)

// nameSuggestsSmallConfigList is nameSuggestsSmallConfigList: only a weak hint, it applies when the array's size is
// unknown, never over a database read or request payload. The iteration argument is nil where the caller omits it.
func nameSuggestsSmallConfigList(context *rule.Context, receiver *ast.Node, iteration *ast.Node) bool {
	name, named := receiverName(receiver)
	return named &&
		(smallConfigListNames[name] || smallConfigSuffixPattern.MatchString(name)) &&
		!independentLookupInputs(context, receiver, iteration) &&
		!isKnownDataSource(context, receiver, 0)
}

// isAwaitedAllMember is isAwaitedAllMember: `const [rows, other] = await Promise.all([repo.find(), ...])`, the
// member's own promise is the source.
func isAwaitedAllMember(element *ast.Node, isKnown func(expression *ast.Node) bool) bool {
	pattern := element.Parent
	declaration := pattern.Parent
	if pattern.Kind != ast.KindArrayBindingPattern || declaration.Kind != ast.KindVariableDeclaration || declaration.Initializer() == nil {
		return false
	}
	initializer := declaration.Initializer()
	if initializer.Kind == ast.KindAwaitExpression {
		initializer = initializer.Expression()
	}
	all := callsyntax.SkipOuterExpressions(initializer)
	if all.Kind != ast.KindCallExpression || len(tsx.Arguments(all)) == 0 {
		return false
	}
	promises := callsyntax.SkipOuterExpressions(tsx.Arguments(all)[0])
	if promises.Kind != ast.KindArrayLiteralExpression {
		return false
	}
	index := indexOfNode(pattern.AsBindingPattern().Elements.Nodes, element)
	sources := promises.AsArrayLiteralExpression().Elements.Nodes
	return index >= 0 && index < len(sources) && isKnown(sources[index])
}

// isKnownDataSource is isKnownDataSource: a database read, request payload array or parsed file is a source whose
// size follows the data, not the code.
func isKnownDataSource(context *rule.Context, expression *ast.Node, depth int) bool {
	if depth >= maxBoundDepth {
		return false
	}
	value := callsyntax.SkipOuterExpressions(expression)
	next := func(child *ast.Node) bool { return isKnownDataSource(context, child, depth+1) }
	switch value.Kind {
	case ast.KindAwaitExpression:
		return next(value.Expression())
	case ast.KindIdentifier:
		declaration := valueDeclarationAt(context, value)
		if declaration != nil && declaration.Kind == ast.KindBindingElement {
			return isAwaitedAllMember(declaration, next)
		}
		return declaration != nil &&
			declaration.Kind == ast.KindVariableDeclaration &&
			declaration.Initializer() != nil &&
			next(declaration.Initializer())
	case ast.KindNewExpression:
		arguments := tsx.Arguments(value)
		return len(arguments) > 0 && next(arguments[0])
	case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
		return readsRequestPayload(value)
	case ast.KindArrayLiteralExpression:
		for _, element := range value.AsArrayLiteralExpression().Elements.Nodes {
			if element.Kind == ast.KindSpreadElement && next(element.Expression()) {
				return true
			}
		}
		return false
	}
	if value.Kind != ast.KindCallExpression || value.Expression().Kind != ast.KindPropertyAccessExpression {
		return false
	}
	method := value.Expression().Name().Text()
	if databaseReadMethods[method] || parsingMethods[method] {
		return true
	}
	if arrayDerivingMethods[method] {
		return next(value.Expression().Expression())
	}
	arguments := tsx.Arguments(value)
	return method == "from" && len(arguments) > 0 && next(arguments[0])
}

// readsRequestPayload is the access-chain loop of isKnownDataSource: some link of the chain reads `.body` or
// `.query`.
func readsRequestPayload(value *ast.Node) bool {
	for node := value; isAccessExpression(node); node = callsyntax.SkipOuterExpressions(node.Expression()) {
		if node.Kind == ast.KindPropertyAccessExpression && requestPayloadNames[node.Name().Text()] {
			return true
		}
	}
	return false
}

// copiedFromSet is copiedFromSet.
func copiedFromSet(context *rule.Context, receiver *ast.Node) bool {
	initializer := declaredInitializer(valueDeclarationAt(context, callsyntax.SkipOuterExpressions(receiver)))
	if initializer == nil {
		return false
	}
	copied := callsyntax.SkipOuterExpressions(initializer)
	var source *ast.Node
	if copied.Kind == ast.KindArrayLiteralExpression &&
		len(copied.AsArrayLiteralExpression().Elements.Nodes) == 1 &&
		copied.AsArrayLiteralExpression().Elements.Nodes[0].Kind == ast.KindSpreadElement {
		source = copied.AsArrayLiteralExpression().Elements.Nodes[0].Expression()
	} else if copied.Kind == ast.KindCallExpression &&
		len(tsx.Arguments(copied)) == 1 &&
		copied.Expression().Kind == ast.KindPropertyAccessExpression &&
		copied.Expression().Name().Text() == "from" &&
		standardInterface(context, copied) == "ArrayConstructor" {
		source = tsx.Arguments(copied)[0]
	}
	return source != nil && nativeCollection(context, source, setTypes)
}

// testsAbsence is testsAbsence: `values.indexOf(value) === -1` and `< 0` ask whether the value is absent, so the Set
// lookup that replaces them is negated.
func testsAbsence(call *ast.Node) bool {
	comparison := call.Parent
	if comparison.Kind != ast.KindBinaryExpression || comparison.AsBinaryExpression().Left != call {
		return false
	}
	kind := comparison.AsBinaryExpression().OperatorToken.Kind
	return kind == ast.KindEqualsEqualsEqualsToken || kind == ast.KindEqualsEqualsToken || kind == ast.KindLessThanToken
}

// isPublicMethodTakingBothCollections is the condition of the first `if` of checkMembership that sets the public
// method note: a `values.every((item) => keys.includes(item))` return of a public method whose parameters are
// both collections.
func isPublicMethodTakingBothCollections(context *rule.Context, call *ast.Node, owner *ast.Node, input *ast.Node) bool {
	statement := outermostExpression(owner.Parent).Parent
	var enclosingMethod *ast.Node
	if statement.Parent != nil {
		enclosingMethod = statement.Parent.Parent
	}
	if statement.Kind != ast.KindReturnStatement ||
		statement.Parent.Kind != ast.KindBlock ||
		enclosingMethod == nil ||
		enclosingMethod.Kind != ast.KindMethodDeclaration ||
		ast.IsPrivateIdentifier(enclosingMethod.Name()) ||
		ast.GetCombinedModifierFlags(enclosingMethod)&(ast.ModifierFlagsPrivate|ast.ModifierFlagsProtected) != 0 {
		return false
	}
	for _, collection := range []*ast.Node{input, call.Expression().Expression()} {
		collectionDeclaration := valueDeclarationAt(context, collection)
		if indexOfNode(enclosingMethod.Parameters(), collectionDeclaration) < 0 {
			return false
		}
	}
	return true
}

// isEveryOrSomeMembership is the first condition of checkMembership: the lookup is the body of an arrow function
// passed to every() or some().
func isEveryOrSomeMembership(call *ast.Node, owner *ast.Node, input *ast.Node) bool {
	if input == nil ||
		owner.Kind != ast.KindArrowFunction ||
		owner.Body() != call ||
		input.Kind != ast.KindIdentifier ||
		call.Expression().Expression().Kind != ast.KindIdentifier ||
		owner.Parent.Kind != ast.KindCallExpression ||
		owner.Parent.Expression().Kind != ast.KindPropertyAccessExpression {
		return false
	}
	method := owner.Parent.Expression().Name().Text()
	return method == "every" || method == "some"
}

// checkMembership is checkMembership. An empty reason stands for undefined.
func checkMembership(context *rule.Context, call *ast.Node) {
	arguments := tsx.Arguments(call)
	if len(arguments) != 1 || arguments[0].Kind == ast.KindSpreadElement {
		return
	}
	owner := reusableArrayOwner(context, call)
	if owner == nil {
		return
	}
	method := call.Expression().Name().Text()
	input := iterationInput(owner)
	reason := ""
	if isEveryOrSomeMembership(call, owner, input) && isPublicMethodTakingBothCollections(context, call, owner, input) {
		reason = fmt.Sprintf("This public method receives both collections from its callers. Check how many keys they request; building a Set for a single lookup can cost more than %s().", method)
	}
	if input != nil &&
		findRepeatOwner(context, owner) == nil &&
		arraySizeBound(context, input, 0, true) <= smallLiteralLimit {
		reason = "The iteration starts from a small bounded source; check whether it grows through an alias before building a Set."
	}
	// Unknown size is the weakest reason, so test, seed or polling context found for the same site takes precedence.
	if reason == "" {
		reason = reportcontext.RepeatedReviewContext(context, call.Expression().Name(), membershipRuleID)
	}
	if reason == "" && nameSuggestsSmallConfigList(context, call.Expression().Expression(), nil) {
		reason = smallConfigListReason
	}
	if reason == "" && isEnvironmentList(context, call.Expression().Expression()) {
		reason = "This lookup scans a list parsed from environment configuration or a configuration service. Check its deployed length and lookup frequency before building a Set."
	}
	if reason == "" && !isKnownDataSource(context, call.Expression().Expression(), 0) {
		reason = unknownSizeReason
	}
	// indexOf() uses strict equality, which never matches NaN; Set.has() does, so the advice says so when the
	// searched value may be NaN.
	nanNote := ""
	if method == "indexOf" && mayBeNaN(context.Checker.GetTypeAtLocation(arguments[0])) {
		nanNote = " Unlike indexOf(), a Set also finds NaN."
	}
	negation := ""
	if method == "indexOf" && testsAbsence(call) {
		negation = "!"
	}
	message := fmt.Sprintf("Each %s() can rescan this array, so many lookups cost quadratic time. Build `const lookup = new Set(values)` once outside the iteration and call `%slookup.has(value)` if membership is stable.%s", method, negation, nanNote)
	if copiedFromSet(context, call.Expression().Expression()) {
		message = fmt.Sprintf("This array was copied from a Set and is then searched with %s() repeatedly, scanning it each time. Keep the original Set and call `%sset.has(value)`; keep the array only where order matters.%s", method, negation, nanNote)
	}
	context.Report(call.Expression().Name(), membershipRuleID, message, reason, nil)
}

// mayBeNaN is `typeParts(searched).some((part) => !(part.flags & neverNaNFlags))`.
func mayBeNaN(searched *checker.Type) bool {
	for _, part := range typeParts(searched) {
		if part.Flags()&neverNaNFlags == 0 {
			return true
		}
	}
	return false
}
