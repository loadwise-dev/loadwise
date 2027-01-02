package collectionscollection

import (
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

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
const smallConfigListReason = "The receiver's name suggests a short list, such as options, filters or roles; dismiss if it stays a handful of items."

var smallConfigListNames = map[string]bool{
	"filters": true, "options": true, "props": true, "columns": true, "fields": true, "roles": true,
	"permissions": true, "tabs": true, "steps": true,
}

const smallConstantReason = "The searched collection is a constant literal of at most 32 entries, so each lookup scans a bounded list; assess only if that bound is expected to grow."
const childListReason = "Looks up within one record's own child list (such as one product's options or one run's steps), which usually holds a handful of entries; assess only if that list grows with stored data."
const selectionReason = "The iterated values are a condition-selected subset of this same list, so the cost depends on how many entries match; assess only if most of the list can match."
const printableKeyFlags = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBigIntLike | checker.TypeFlagsBooleanLike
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

var smallConfigSuffixPattern = jsre.MustCompile(
	`^(?:providers|origins|candidates|hosts)$|(?:Filters|Options|Props|Columns|Fields|Roles|Permissions|Tabs|Steps|Providers|Origins|Candidates|Hosts)$`, "")

// Only a weak hint, it applies when the array's size is
// unknown, never over a database read or request payload. The iteration argument is nil where the caller omits it.
func nameSuggestsSmallConfigList(context *rule.Context, receiver *ast.Node, iteration *ast.Node) bool {
	name, named := receiverName(receiver)
	return named &&
		(smallConfigListNames[name] || smallConfigSuffixPattern.Test(name)) &&
		!independentLookupInputs(context, receiver, iteration) &&
		!isKnownDataSource(context, receiver, 0)
}

func isLocalStrategyRegistry(context *rule.Context, registry *ast.Node) bool {
	if !ast.IsIdentifier(registry) || registry.Text() != "strategies" {
		return false
	}
	binding := astkit.ValueDeclaration(registry, context.Checker)
	if binding == nil || !ast.IsVariableDeclaration(binding) || tsx.Parent(binding).Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	if ast.GetSourceFileOfNode(binding) != ast.GetSourceFileOfNode(registry) || binding.Initializer() == nil {
		return false
	}
	initializer := callsyntax.SkipOuterExpressions(binding.Initializer())
	return ast.IsObjectLiteralExpression(initializer) && len(initializer.AsObjectLiteralExpression().Properties.Nodes) == 0
}

var routeStrategiesPattern = jsre.MustCompile("^(?:routeStrategies|strategiesForRoute)$", "")

// A route can select one configured list from a registry. Report the lookup as contextual
// because this does not bound the number of registrations in applications that extend it.
func isRouteStrategyList(context *rule.Context, receiver *ast.Node) bool {
	list := callsyntax.SkipOuterExpressions(receiver)
	if !ast.IsIdentifier(list) || !routeStrategiesPattern.Test(list.Text()) {
		return false
	}
	constant := collections.UnchangedConstant(list, context.Checker)
	if constant == nil {
		return false
	}
	selection := callsyntax.SkipOuterExpressions(constant.Binding.Initializer())
	if !ast.IsConditionalExpression(selection) {
		return false
	}
	configured := callsyntax.SkipOuterExpressions(selection.AsConditionalExpression().WhenTrue)
	fallback := callsyntax.SkipOuterExpressions(selection.AsConditionalExpression().WhenFalse)
	return ast.IsElementAccessExpression(configured) && isLocalStrategyRegistry(context, tsx.Unreparse(configured.Expression())) && ast.IsArrayLiteralExpression(fallback) && len(fallback.Elements()) == 0
}

// A database read, request payload array or parsed file is a source whose
// size follows the data, not the code.
func isKnownDataSource(context *rule.Context, expression *ast.Node, depth int) bool {
	if depth >= collections.MaxBoundDepth {
		return false
	}
	value := callsyntax.SkipOuterExpressions(expression)
	next := func(child *ast.Node) bool { return isKnownDataSource(context, child, depth+1) }
	switch value.Kind {
	case ast.KindAwaitExpression:
		return next(value.Expression())
	case ast.KindIdentifier:
		declaration := astkit.ValueDeclaration(value, context.Checker)
		if declaration != nil && declaration.Kind == ast.KindBindingElement {
			source := ormprisma.PromiseAllBinding(declaration, context)
			return source != nil && next(source)
		}
		return declaration != nil &&
			declaration.Kind == ast.KindVariableDeclaration &&
			declaration.Initializer() != nil &&
			next(declaration.Initializer())
	case ast.KindNewExpression:
		arguments := tsx.Arguments(value)
		return len(arguments) > 0 && next(tsx.Unreparse(arguments[0]))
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
	if value.Kind != ast.KindCallExpression || tsx.Unreparse(value.Expression()).Kind != ast.KindPropertyAccessExpression {
		return false
	}
	method := tsx.Unreparse(value.Expression()).Name().Text()
	if databaseReadMethods[method] || parsingMethods[method] {
		return true
	}
	if arrayDerivingMethods[method] {
		return next(tsx.Unreparse(value.Expression()).Expression())
	}
	arguments := tsx.Arguments(value)
	return method == "from" && len(arguments) > 0 && next(tsx.Unreparse(arguments[0]))
}

// readsRequestPayload is the access-chain loop of isKnownDataSource: some link of the chain reads `.body` or
// `.query`.
func readsRequestPayload(value *ast.Node) bool {
	for node := value; collections.IsAccessExpression(node); node = callsyntax.SkipOuterExpressions(node.Expression()) {
		if node.Kind == ast.KindPropertyAccessExpression && requestPayloadNames[node.Name().Text()] {
			return true
		}
	}
	return false
}

func copiedFromSet(context *rule.Context, receiver *ast.Node) bool {
	initializer := collections.DeclaredInitializer(astkit.ValueDeclaration(callsyntax.SkipOuterExpressions(receiver), context.Checker))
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
		tsx.Unreparse(copied.Expression()).Kind == ast.KindPropertyAccessExpression &&
		tsx.Unreparse(copied.Expression()).Name().Text() == "from" {
		if name, _ := collections.StandardInterface(copied, context.Checker); name != "ArrayConstructor" {
			return false
		}
		source = tsx.Arguments(copied)[0]
	}
	return source != nil && collections.NativeCollection(tsx.Unreparse(source), collections.SetTypes, context.Checker)
}

// `values.indexOf(value) === -1` and `< 0` ask whether the value is absent, so the Set
// lookup that replaces them is negated.
func testsAbsence(call *ast.Node) bool {
	comparison := tsx.Parent(call)
	if comparison.Kind != ast.KindBinaryExpression || tsx.Unreparse(comparison.AsBinaryExpression().Left) != call {
		return false
	}
	kind := comparison.AsBinaryExpression().OperatorToken.Kind
	return kind == ast.KindEqualsEqualsEqualsToken || kind == ast.KindEqualsEqualsToken || kind == ast.KindLessThanToken
}

// isPublicMethodTakingBothCollections is the condition of the first `if` of checkMembership that sets the public
// method note: a `values.every((item) => keys.includes(item))` return of a public method whose parameters are
// both collections.
func isPublicMethodTakingBothCollections(context *rule.Context, call *ast.Node, owner *ast.Node, input *ast.Node) bool {
	statement := tsx.Parent(sharedmisc.OutermostExpression(tsx.Parent(owner)))
	var enclosingMethod *ast.Node
	if tsx.Parent(statement) != nil {
		enclosingMethod = tsx.Parent(tsx.Parent(statement))
	}
	if statement.Kind != ast.KindReturnStatement ||
		tsx.Parent(statement).Kind != ast.KindBlock ||
		enclosingMethod == nil ||
		enclosingMethod.Kind != ast.KindMethodDeclaration ||
		ast.IsPrivateIdentifier(enclosingMethod.Name()) ||
		ast.GetCombinedModifierFlags(enclosingMethod)&(ast.ModifierFlagsPrivate|ast.ModifierFlagsProtected) != 0 {
		return false
	}
	for _, collection := range []*ast.Node{input, tsx.Unreparse(call.Expression().Expression())} {
		collectionDeclaration := astkit.ValueDeclaration(collection, context.Checker)
		if slices.Index(tsx.Parameters(enclosingMethod), collectionDeclaration) < 0 {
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
		tsx.Unreparse(owner.Body()) != call ||
		input.Kind != ast.KindIdentifier ||
		tsx.Unreparse(call.Expression().Expression()).Kind != ast.KindIdentifier ||
		tsx.Parent(owner).Kind != ast.KindCallExpression ||
		tsx.Unreparse(tsx.Parent(owner).Expression()).Kind != ast.KindPropertyAccessExpression {
		return false
	}
	method := tsx.Unreparse(tsx.Parent(owner).Expression()).Name().Text()
	return method == "every" || method == "some"
}

// An empty reason stands for undefined.
func CheckMembership(call model.MethodCall, context *rule.Context) {
	arguments := tsx.Arguments(call)
	if len(arguments) != 1 || tsx.Unreparse(arguments[0]).Kind == ast.KindSpreadElement {
		return
	}
	owner := collections.ReusableArrayOwner(call, context.Checker)
	if owner == nil {
		return
	}
	method := call.Expression().Name().Text()
	input := collections.IterationInput(owner)
	reason := ""
	if isEveryOrSomeMembership(call, owner, input) && isPublicMethodTakingBothCollections(context, call, owner, input) {
		reason = fmt.Sprintf("This public method receives both collections from its callers. Check how many keys they request; building a Set for a single lookup can cost more than %s().", method)
	}
	if input != nil &&
		collections.FindRepeatOwner(owner, context.Checker) == nil &&
		collections.ArraySizeBound(input, context.Checker, 0, true) <= collections.SmallLiteralLimit {
		reason = "The iteration starts from a small bounded source; check whether it grows through an alias before building a Set."
	}
	// Unknown size is the weakest reason, so test, seed or polling context found for the same site takes precedence.
	if reason == "" {
		reason = requestnode.RepeatedReviewContext(context, call.Expression().Name(), membershipRuleID, ast.GetSourceFileOfNode(call))
	}
	if reason == "" && nameSuggestsSmallConfigList(context, tsx.Unreparse(call.Expression().Expression()), nil) {
		reason = smallConfigListReason
	}
	if reason == "" && isEnvironmentList(context, tsx.Unreparse(call.Expression().Expression())) {
		reason = "This lookup scans a list parsed from environment configuration or a configuration service. Check its deployed length and lookup frequency before building a Set."
	}
	if reason == "" && !isKnownDataSource(context, tsx.Unreparse(call.Expression().Expression()), 0) {
		reason = unknownSizeReason
	}
	// indexOf() uses strict equality, which never matches NaN; Set.has() does, so the advice says so when the
	// searched value may be NaN.
	searched := context.Checker.GetTypeAtLocation(tsx.Unreparse(arguments[0]))
	canMatchNaN := mayBeNaN(searched)
	nanNote := ""
	if method == "indexOf" && canMatchNaN {
		nanNote = " Unlike indexOf(), a Set also finds NaN."
	}
	negation := ""
	if method == "indexOf" && testsAbsence(call) {
		negation = "!"
	}
	message := fmt.Sprintf("Each %s() can rescan this array, so many lookups cost quadratic time. Build `const lookup = new Set(values)` once outside the iteration and call `%slookup.has(value)` if membership is stable.%s", method, negation, nanNote)
	if copiedFromSet(context, tsx.Unreparse(call.Expression().Expression())) {
		message = fmt.Sprintf("This array was copied from a Set and is then searched with %s() repeatedly, scanning it each time. Keep the original Set and call `%sset.has(value)`; keep the array only where order matters.%s", method, negation, nanNote)
	}
	var details *rule.Object
	if reason == "" && method == "includes" && comparesQueryPartitions(call, owner, input, context.Checker) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.PartitionMembership)
	}
	context.Report(call.Expression().Name(), membershipRuleID, message, reason, details)
}

// mayBeNaN is `collections.TypeParts(searched).some((part) => !(part.flags & neverNaNFlags))`.
func mayBeNaN(searched *checker.Type) bool {
	for _, part := range collections.TypeParts(searched) {
		if part.Flags()&neverNaNFlags == 0 {
			return true
		}
	}
	return false
}

func CheckRebuiltLookup(call model.MethodCall, context *rule.Context) {
	constructed := callsyntax.SkipOuterExpressions(call.Expression().Expression())
	if !ast.IsNewExpression(constructed) || !ast.IsIdentifier(tsx.Unreparse(constructed.Expression())) || len(tsx.Arguments(constructed)) != 1 || len(tsx.Arguments(call)) != 1 {
		return
	}
	constructor := tsx.Unreparse(constructed.Expression())
	if constructor.Text() != "Map" && (constructor.Text() != "Set" || call.Expression().Name().Text() != "has") {
		return
	}
	source := callsyntax.SkipOuterExpressions(tsx.Arguments(constructed)[0])
	if !ast.IsIdentifier(source) {
		return
	}
	owner := collections.FindRepeatOwner(call, context.Checker)
	if owner == nil {
		return
	}
	symbol := collections.ExternalBinding(source, owner, context.Checker)
	if symbol == nil || !collections.NativeCollection(source, collections.RepeatableCollections, context.Checker) {
		return
	}
	declaration := astkit.ValueDeclaration(constructor, context.Checker)
	if declaration == nil || !reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) || collections.MayChange(symbol, owner, context.Checker) {
		return
	}
	context.Report(constructed, "rebuild-lookup-in-loop", fmt.Sprintf("Each iteration rebuilds this %s from the same source, repeating the full copy. Construct it once before the loop and reuse it if the source does not change meanwhile.", constructor.Text()), "", nil)
}

func keyBinding(context *rule.Context, expression *ast.Node) *ast.Node {
	root := callsyntax.SkipOuterExpressions(expression)
	for ast.IsPropertyAccessExpression(root) {
		root = callsyntax.SkipOuterExpressions(root.Expression())
	}
	if !ast.IsIdentifier(root) {
		return nil
	}
	binding := astkit.ValueDeclaration(root, context.Checker)
	// A destructured name belongs to the parameter or variable that holds the whole item.
	if binding != nil && ast.IsBindingElement(binding) {
		return tsx.FindAncestor(binding, func(node *ast.Node) bool { return ast.IsParameterDeclaration(node) || ast.IsVariableDeclaration(node) })
	}
	return binding
}

type packageTypeTest func(*ast.Node, []string, []string) bool

var packageTypeTestKey = rule.NewKey[packageTypeTest]("R-perf-collections-collection.packageTypeTest")

// Only the driver's own conversion is recognised. Other toString implementations can perform
// arbitrary work.
func objectIdProjection(expression *ast.Node, context *rule.Context) *ast.Node {
	call := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 0 || ast.IsOptionalChain(call) {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "toString" {
		return nil
	}
	isPackageType := packageTypeTestKey.InFile(context, func() packageTypeTest { return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker) })
	objectIdPackages := []string{"bson", "mongodb", "mongoose"}
	objectIdTypes := []string{"ObjectId"}
	receiver := tsx.Unreparse(callee.Expression())
	if !isPackageType(receiver, objectIdPackages, objectIdTypes) {
		return nil
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return nil
	}
	owner := tsx.Parent(signature.Declaration())
	if owner != nil && ast.IsClassDeclaration(owner) && owner.Name() != nil && isPackageType(owner.Name(), objectIdPackages, objectIdTypes) {
		return receiver
	}
	return nil
}

// Restrict destructuring to joins on the same field. Comparisons between unrelated
// names often map a small set of choices or rename a fixed list of fields.
func comparesLookupProperty(parameter *ast.Node, comparison *ast.BinaryExpression) bool {
	pattern := parameter.Name()
	if !ast.IsObjectBindingPattern(pattern) || len(pattern.Elements()) != 1 ||
		parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	field := pattern.Elements()[0].AsBindingElement()
	if field.DotDotDotToken != nil || field.Initializer != nil || field.Name() == nil || !ast.IsIdentifier(field.Name()) {
		return false
	}
	key := field.PropertyName
	if key == nil {
		key = field.Name()
	}
	item, probe := callsyntax.SkipOuterExpressions(comparison.Left), callsyntax.SkipOuterExpressions(comparison.Right)
	if ast.IsIdentifier(probe) {
		item, probe = probe, item
	}
	return ast.IsIdentifier(key) && ast.IsIdentifier(item) && item.Text() == field.Name().Text() &&
		ast.IsPropertyAccessExpression(probe) && probe.Name().Text() == key.Text()
}

func lookupReturn(predicate *ast.Node) *ast.Node {
	result := tsx.Unreparse(predicate.Body())
	if ast.IsBlock(result) {
		statements := tsx.Statements(result)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
			return nil
		}
		result = statements[0].Expression()
	}
	return callsyntax.SkipOuterExpressions(result)
}

// The `===` comparison a find() predicate returns, with the predicate's single item parameter.
func findComparison(call *ast.Node) *model.FindComparison {
	arguments := tsx.Arguments(call)
	var firstArgument *ast.Node
	if len(arguments) > 0 {
		firstArgument = tsx.Unreparse(arguments[0])
	}
	predicate := collections.SyncCallback(firstArgument)
	if len(arguments) != 1 || predicate == nil {
		return nil
	}
	parameters := tsx.Parameters(predicate)
	if len(parameters) == 0 {
		return nil
	}
	comparison := lookupReturn(predicate)
	if comparison == nil || !ast.IsBinaryExpression(comparison) || comparison.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return nil
	}
	if !collections.HasIdentifierName(parameters[0]) && !comparesLookupProperty(parameters[0], comparison.AsBinaryExpression()) {
		return nil
	}
	return &model.FindComparison{InnerBinding: parameters[0], Comparison: comparison}
}

// The predicate overload can return a narrower element type. A regular Map loses that public return type.
func narrowsFindResult(call *ast.Node, typeChecker *checker.Checker) bool {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil || !ast.IsFunctionLike(signature.Declaration()) {
		return false
	}
	parameters := tsx.Parameters(signature.Declaration())
	if len(parameters) == 0 {
		return false
	}
	predicateType := tsx.DeclaredType(parameters[0])
	return predicateType != nil && ast.IsFunctionTypeNode(predicateType) && ast.IsTypePredicateNode(predicateType.Type())
}

// `item.key === probe` in a find() predicate: the item side, its key path after the parameter, and the probe.
func findKeySides(call *ast.Node) *model.FindKeySides {
	found := findComparison(call)
	// The index rewrite needs a property path rooted at the item parameter.
	if found == nil || !collections.HasIdentifierName(found.InnerBinding) {
		return nil
	}
	parameterName := found.InnerBinding.Name().Text()
	comparison := found.Comparison.AsBinaryExpression()
	sides := [2]*ast.Node{callsyntax.SkipOuterExpressions(comparison.Left), callsyntax.SkipOuterExpressions(comparison.Right)}
	for index, side := range sides {
		root := side
		var segments []string
		for ast.IsPropertyAccessExpression(root) {
			separator := "."
			if root.QuestionDotToken() != nil {
				separator = "?."
			}
			segments = append(segments, separator+root.Name().Text())
			root = callsyntax.SkipOuterExpressions(tsx.Unreparse(root.Expression()))
		}
		if len(segments) > 0 && ast.IsIdentifier(root) && root.Text() == parameterName {
			slices.Reverse(segments)
			return &model.FindKeySides{
				Parameter: found.InnerBinding,
				Item:      side,
				Path:      strings.Join(segments, ""),
				Probe:     sides[1-index],
			}
		}
	}
	return nil
}

// A key type whose text names no declaration, so it can be written anywhere in the file.
func printableKeyType(keyType *checker.Type) bool {
	for _, part := range collections.TypeParts(keyType) {
		if part.Flags()&(printableKeyFlags|nullishFlags) == 0 || part.Flags()&checker.TypeFlagsEnumLike != 0 {
			return false
		}
	}
	return true
}

type lookupKey struct {
	receiver *ast.Symbol
	path     string
}

type findProbe struct {
	call, value *ast.Node
}

type lookupGroup struct {
	pending       []findProbe
	types         []*checker.Type
	optionalProbe bool
}

type lookupGroups map[lookupKey]*lookupGroup

var probeCache = rule.NewKey[lookupGroups]("R-perf-collections-collection.probeCache")

// Group the file in one walk. Resolve types only for groups used by a finding.
func indexFindProbes(context *rule.Context, knownKey lookupKey, known findProbe) lookupGroups {
	groups := make(lookupGroups)
	add := func(key lookupKey, probe findProbe) {
		group := groups[key]
		if group == nil {
			group = &lookupGroup{}
			groups[key] = group
		}
		group.pending = append(group.pending, probe)
	}
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		// Reuse the triggering lookup at its source position to preserve probe order.
		if node == known.call {
			add(knownKey, known)
			return
		}
		callee := tsx.Unreparse(node.Expression())
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "find" {
			return
		}
		receiver := tsx.Unreparse(callee.Expression())
		if !ast.IsIdentifier(receiver) {
			return
		}
		sides := findKeySides(node)
		if sides == nil {
			return
		}
		key := lookupKey{receiver: context.Checker.GetSymbolAtLocation(receiver), path: sides.Path}
		add(key, findProbe{call: node, value: sides.Probe})
	})
	return groups
}

func (group *lookupGroup) probeTypes(context *rule.Context) []*checker.Type {
	if group == nil {
		return nil
	}
	if group.pending == nil {
		return group.types
	}
	typeChecker := context.Checker
	group.types = make([]*checker.Type, 0, len(group.pending))
	seen := make(map[*checker.Type]bool)
	for _, probe := range group.pending {
		if narrowsFindResult(probe.call, typeChecker) {
			group.types = nil
			break
		}
		// The overload belongs to the call. Only the later assignability
		// checks can share a type, in first-seen order for the covering key.
		probeType := typeChecker.GetTypeAtLocation(probe.value)
		// A loose root config erases undefined even when a stricter package checks
		// this edit. Inspect each probe before deduplicating its apparent type.
		if !group.optionalProbe && !context.StrictNullChecks() && ast.IsPropertyAccessExpression(probe.value) {
			property := typeChecker.GetSymbolAtLocation(probe.value.Name())
			group.optionalProbe = ast.IsOptionalChain(probe.value) || property != nil && property.Flags&ast.SymbolFlagsOptional != 0
		}
		if len(group.pending) > 1 {
			if seen[probeType] {
				continue
			}
			seen[probeType] = true
		}
		group.types = append(group.types, probeType)
	}
	group.pending = nil
	return group.types
}

func lookupKeyText(typeChecker *checker.Checker, covering *checker.Type, optionalProbe bool) string {
	if covering == nil {
		return "unknown"
	}
	// The native checker can truncate long unions with "...".
	text := typeChecker.TypeToString(covering)
	if text == "" || strings.Contains(text, "...") {
		return "unknown"
	}
	// Check constituents rather than spelling. An alias may include undefined,
	// while the string literal "undefined" cannot accept a missing property.
	if optionalProbe && !slices.ContainsFunc(collections.TypeParts(covering), func(part *checker.Type) bool {
		return part.Flags()&(checker.TypeFlagsUndefined|checker.TypeFlagsVoid) != 0
	}) {
		return text + " | undefined"
	}
	return text
}

// Only share probes. Each use may narrow its receiver differently.
// The site fix needs a printable Map key covering all probes, whether the key type can be inferred,
// whether NaN needs filtering for strict equality, and whether eager indexing can invoke a getter or throw.
func findLookupFacts(call model.MethodCall, sides *model.FindKeySides, context *rule.Context) *model.FindLookupFacts {
	receiver := tsx.Unreparse(call.Expression().Expression())
	if !ast.IsIdentifier(receiver) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil {
		return nil
	}
	keyType := context.Checker.GetTypeAtLocation(sides.Item)
	key := lookupKey{receiver: symbol, path: sides.Path}
	groups := probeCache.InFile(context, func() lookupGroups {
		return indexFindProbes(context, key, findProbe{call: call, value: sides.Probe})
	})
	group := groups[key]
	probeTypes := group.probeTypes(context)
	if probeTypes == nil {
		return nil
	}
	allAssignable := func(types []*checker.Type, target *checker.Type) bool {
		for _, source := range types {
			if !context.Checker.IsTypeAssignableTo(source, target) {
				return false
			}
		}
		return true
	}
	inferKey := allAssignable(probeTypes, keyType)
	var covering *checker.Type
	if inferKey && printableKeyType(keyType) {
		covering = keyType
	} else {
		for _, candidate := range probeTypes {
			if printableKeyType(candidate) && context.Checker.IsTypeAssignableTo(keyType, candidate) && allAssignable(probeTypes, candidate) {
				covering = candidate
				break
			}
		}
	}
	elementType := context.Checker.GetTypeAtLocation(sides.Parameter)
	var declarations []*ast.Node
	if property := context.Checker.GetSymbolAtLocation(sides.Item.Name()); property != nil {
		declarations = property.Declarations
	}
	keyText := lookupKeyText(context.Checker, covering, group.optionalProbe)
	return &model.FindLookupFacts{
		KeyType: keyText, InferKey: inferKey && !group.optionalProbe, NumericKey: mayBeNaN(keyType),
		Eager: ast.IsIdentifier(tsx.Unreparse(sides.Item.Expression())) &&
			!slices.ContainsFunc(collections.TypeParts(elementType), func(part *checker.Type) bool {
				return part.Flags()&(nullishFlags|checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0
			}) &&
			!slices.ContainsFunc(declarations, ast.IsGetAccessorDeclaration),
	}
}

func findDetails(call model.MethodCall, projections [2]*ast.Node, context *rule.Context) *rule.Object {
	if narrowsFindResult(call, context.Checker) {
		return rule.NewObject().Set("narrowsFindResult", true)
	}
	if projections[0] != nil || projections[1] != nil {
		return nil
	}
	sides := findKeySides(call)
	if sides == nil {
		return nil
	}
	facts := findLookupFacts(call, sides, context)
	if facts == nil {
		return nil
	}
	return rule.NewObject().Set("findLookup", findLookupObject(facts))
}

func findLookupObject(facts *model.FindLookupFacts) *rule.Object {
	return rule.NewObject().Set("keyType", facts.KeyType).Set("inferKey", facts.InferKey).Set("numericKey", facts.NumericKey).Set("eager", facts.Eager)
}

// A lookup in the guard itself still runs on successful input.
func findBuildsDiagnostic(owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsFunctionLike(owner) {
		return false
	}
	block := tsx.FindAncestor(tsx.Parent(owner), func(node *ast.Node) bool {
		return ast.IsBlock(node) || ast.IsFunctionLike(node)
	})
	if block == nil || !ast.IsBlock(block) || !ast.IsIfStatement(tsx.Parent(block)) {
		return false
	}
	statements := tsx.Statements(block)
	if len(statements) == 1 {
		return ast.IsThrowStatement(statements[0])
	}
	if len(statements) != 2 || !ast.IsVariableStatement(statements[0]) || !ast.IsThrowStatement(statements[1]) {
		return false
	}
	declaration := tsx.Parent(tsx.Parent(owner))
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) ||
		tsx.Parent(tsx.Parent(declaration)) != statements[0] {
		return false
	}
	return len(coresyntaxast.ReferencesOf(declaration.Name(), statements[1], typeChecker)) > 0
}

func findReturnsFirstProbe(call model.MethodCall, owner model.RepeatOwner, context *rule.Context) bool {
	if !ast.IsForOfStatement(owner) || !ast.IsVariableDeclarationList(owner.Initializer()) || call.Expression().Name().Text() != "find" {
		return false
	}
	guard := tsx.Parent(sharedmisc.OutermostExpression(call))
	if !ast.IsIfStatement(guard) || callsyntax.SkipOuterExpressions(guard.Expression()) != call {
		return false
	}
	exit := guard.AsIfStatement().ThenStatement
	if ast.IsBlock(exit) && len(tsx.Statements(exit)) == 1 {
		exit = tsx.Statements(exit)[0]
	}
	if !ast.IsReturnStatement(exit) || exit.Expression() == nil || !ast.IsIdentifier(exit.Expression()) {
		return false
	}
	probes := owner.Initializer().AsVariableDeclarationList().Declarations.Nodes
	return len(probes) == 1 && ast.IsIdentifier(probes[0].Name()) && keyBinding(context, exit.Expression()) == probes[0]
}

func findReviewReason(call model.MethodCall, owner model.RepeatOwner, projections [2]*ast.Node, context *rule.Context) string {
	receiver := tsx.Unreparse(call.Expression().Expression())
	if projections[0] != nil || projections[1] != nil {
		return "ObjectId string keys require review. Keep the same conversion and first-match behavior when indexing."
	}
	if findBuildsDiagnostic(owner, context.Checker) {
		return "This lookup builds a diagnostic on a branch that throws. Check the size and frequency of failing batches before indexing."
	}
	if findReturnsFirstProbe(call, owner, context) {
		return "The loop returns the first matching candidate. Measure how many candidates it typically tests before paying to index the entire lookup array."
	}
	if isChildListOfOneRecord(context, receiver) {
		return childListReason
	}
	if comparesUiFilters(context, receiver, collections.IterationInput(owner)) {
		return "This compares two snapshots of browser filter settings. Review if a single view can have many active filters."
	}
	if nameSuggestsSmallConfigList(context, receiver, collections.IterationInput(owner)) || isRouteStrategyList(context, receiver) {
		return smallConfigListReason
	}
	if isSmallConstantCollection(context, receiver, 0) {
		return smallConstantReason
	}
	if isSelectionFromLookupList(context, receiver, collections.IterationInput(owner)) {
		return selectionReason
	}
	return ""
}

// Review and confirmation share both traces. A contextual reason only needs the
// receiver traced when a database or request loop could supply confirmation.
func findCollectionEvidence(reason string, domain ormprisma.LoopDomain, receiverSize func() collectionanalysis.CollectionSize) (string, *rule.Object) {
	details := ormprisma.ConfirmedSourceDetails(domain)
	if reason != "" && details == nil {
		return reason, nil
	}
	size := receiverSize()
	if reason == "" {
		if size == collectionanalysis.CollectionSizeBounded {
			return collectionanalysis.BOUNDED_COLLECTION_REASON, nil
		}
		// An uncertain page override still warrants review even though
		// it cannot establish a numeric upper bound.
		reason = domain.Reason
	}
	if details != nil && size == collectionanalysis.CollectionSizeLarge {
		return reason, details.Extra
	}
	return reason, nil
}

// A direct return can run only once. Stop at callbacks and try statements,
// where a return can leave the loop running.
func findExitsLoop(call model.MethodCall, owner model.RepeatOwner) bool {
	if !ast.IsForOfStatement(owner) {
		return false
	}
	statement := tsx.Parent(sharedmisc.OutermostExpression(call))
	if !ast.IsReturnStatement(statement) {
		return false
	}
	parent := tsx.Parent(statement)
	for ast.IsBlock(parent) || ast.IsIfStatement(parent) {
		parent = tsx.Parent(parent)
	}
	return parent == owner
}

var joinLimitKey = rule.NewKey[map[*ast.Node]int]("R-perf-collections-collection.joinLimit")

// Multiple joins in one loop share a control-flow check. An early exit can
// truncate the whole traversal. A plain continue only skips later lookups.
func joinLimit(loop *ast.Node, context *rule.Context) int {
	limits := joinLimitKey.InChecker(context.Checker, func() map[*ast.Node]int { return map[*ast.Node]int{} })
	if limit, known := limits[loop]; known {
		return limit
	}
	limit := loop.End()
	var exits func(*ast.Node) bool
	exits = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsContinueStatement(node) {
			limit = min(limit, node.Pos())
			return node.AsContinueStatement().Label != nil
		}
		return isImmediateExit(node, loop) || node.ForEachChild(exits)
	}
	if exits(loop.AsForInOrOfStatement().Statement) {
		limit = loop.Pos()
	}
	limits[loop] = limit
	return limit
}

// A direct lookup in a for-of join of two caller-supplied arrays.
func joinsRecordArrays(call, loop *ast.Node, context *rule.Context) bool {
	body := loop.AsForInOrOfStatement().Statement
	if !ast.IsBlock(body) || !ast.IsVariableDeclarationList(loop.Initializer()) || loop.Initializer().Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	value := sharedmisc.OutermostExpression(call)
	for ast.IsPropertyAccessExpression(tsx.Parent(value)) {
		value = sharedmisc.OutermostExpression(tsx.Parent(value))
	}
	declaration := tsx.Parent(value)
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() != value || declaration.Parent.Parent.Parent != body {
		return false
	}
	receiver := callsyntax.SkipOuterExpressions(call.Expression().Expression())
	input := callsyntax.SkipOuterExpressions(collections.IterationInput(loop))
	if !ast.IsIdentifier(input) || !ast.IsIdentifier(receiver) {
		return false
	}
	sides := findKeySides(call)
	if sides == nil {
		return false
	}
	if ast.IsIdentifier(sides.Probe) {
		match := firstLookupBinding(body, call)
		if match == nil || !joinsExcludedKeys(input, receiver, loop, sides.Probe, context) || call.Pos() >= joinLimit(loop, context) {
			return false
		}
		writes := collections.WrittenBindings(loop, context.Checker)
		return !writes.Mutated.Has(context.Checker.GetSymbolAtLocation(match)) && !writes.Aliases.Has(match.Text())
	}
	return ast.IsPropertyAccessExpression(sides.Probe) && independentLookupInputs(context, receiver, input) &&
		call.Pos() < joinLimit(loop, context) && stableLookupParameters(receiver, input, tsx.FindAncestor(loop, ast.IsFunctionLike), context)
}

// Excluding known keys does not cap the remaining batch. Require a fresh
// snapshot consumed only by this loop and an independent array of records.
func joinsExcludedKeys(input, receiver, loop, probe *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	filter := sharedmisc.ConstInitializer(input, typeChecker)
	if filter == nil || !ast.IsCallExpression(filter) || !ast.IsPropertyAccessExpression(filter.Expression()) ||
		filter.Expression().Name().Text() != "filter" || len(filter.Arguments()) != 1 {
		return false
	}
	keys := filter.Expression().Expression()
	scope := tsx.FindAncestor(loop, ast.IsFunctionLike)
	if scope == nil || loop.Parent != scope.Body() || !ast.IsIdentifier(keys) || !independentLookupInputs(context, receiver, keys) ||
		sharedmisc.SingleUseConstValue(input, typeChecker, nil) != filter ||
		typeChecker.GetTypeAtLocation(probe).Flags()&(checker.TypeFlagsString|checker.TypeFlagsNumber) == 0 ||
		!collections.IsStandardArrayCall(filter, typeChecker) || !excludesSetMember(filter.Arguments()[0], typeChecker) {
		return false
	}
	for _, array := range []*ast.Node{receiver, keys} {
		parameter := astkit.ValueDeclaration(array, typeChecker)
		if parameter.Parent != scope || parameter.Initializer() != nil || !typeChecker.IsArrayType(typeChecker.GetTypeAtLocation(array)) ||
			hasShortListCallers(array, context) {
			return false
		}
		for _, reference := range coresyntaxast.ReferencesOf(array, scope.Body(), typeChecker) {
			if array != keys || reference.Pos() >= filter.Pos() || !inlineReadArgument(reference) {
				return false
			}
		}
	}
	return true
}

func excludesSetMember(predicate *ast.Node, typeChecker *checker.Checker) bool {
	callback := collections.SyncCallback(predicate)
	if callback == nil || len(tsx.Parameters(callback)) != 1 || !ast.IsIdentifier(tsx.Parameters(callback)[0].Name()) ||
		!ast.IsPrefixUnaryExpression(callback.Body()) {
		return false
	}
	test := callback.Body().AsPrefixUnaryExpression()
	call := test.Operand
	if test.Operator != ast.KindExclamationToken || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) ||
		call.Expression().Name().Text() != "has" || len(call.Arguments()) != 1 || !ast.IsIdentifier(call.Arguments()[0]) ||
		astkit.ValueDeclaration(call.Arguments()[0], typeChecker) != tsx.Parameters(callback)[0] {
		return false
	}
	name, _ := collections.StandardInterface(call, typeChecker)
	return name == "Set" || name == "ReadonlySet"
}

// Permit the keys in an inline query object, but reject aliases, length
// guards and mutations that could limit either list.
func inlineReadArgument(reference *ast.Node) bool {
	value := reference
	for ast.IsPropertyAssignment(value.Parent) && value.Parent.Initializer() == value && ast.IsObjectLiteralExpression(value.Parent.Parent) {
		value = value.Parent.Parent
	}
	call := value.Parent
	return value != reference && ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) &&
		databaseReadMethods[call.Expression().Name().Text()]
}

func stableLookupParameters(receiver, input, scope *ast.Node, context *rule.Context) bool {
	for _, array := range []*ast.Node{receiver, input} {
		symbol := context.Checker.GetSymbolAtLocation(array)
		if symbol == nil || symbol.ValueDeclaration == nil || symbol.ValueDeclaration.Parent != scope ||
			startsAsShortList(array, context.Checker) ||
			!context.Checker.IsArrayType(context.Checker.GetTypeAtLocation(array)) ||
			collections.MayChange(symbol, scope, context.Checker) ||
			collections.WrittenBindings(scope, context.Checker).Aliases.Has(array.Text()) {
			return false
		}
	}
	return true
}

func firstLookupBinding(body, expression *ast.Node) *ast.Node {
	if !ast.IsBlock(body) {
		return nil
	}
	statements := tsx.Statements(body)
	if len(statements) == 0 || !ast.IsVariableStatement(statements[0]) {
		return nil
	}
	list := statements[0].AsVariableStatement().DeclarationList
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if list.Flags&ast.NodeFlagsConst == 0 || len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) ||
		declarations[0].Initializer() != sharedmisc.OutermostExpression(expression) {
		return nil
	}
	return declarations[0].Name()
}

// A filter visits the input without short-circuiting. Require the lookup
// before any callback guard and the filter before any input-length guard.
func filterStartsWithLookup(call, owner, filter *ast.Node, context *rule.Context) bool {
	parameters := tsx.Parameters(owner)
	if len(parameters) != 1 || !ast.IsIdentifier(parameters[0].Name()) || parameters[0].Initializer() != nil ||
		collections.SyncCallback(owner) == nil || len(tsx.Arguments(filter)) != 1 ||
		!collections.IsStandardArrayCall(filter, context.Checker) {
		return false
	}
	match := firstLookupBinding(owner.Body(), call)
	if match == nil && ast.IsReturnStatement(filter.Parent) {
		return searchesFilteredSubset(call, owner, filter, context)
	}
	scope := tsx.FindAncestor(filter, ast.IsFunctionLike)
	if match == nil || scope == nil || !startsWithFilter(scope.Body(), filter) {
		return false
	}
	writes := collections.WrittenBindings(owner, context.Checker)
	if writes.Mutated.Has(context.Checker.GetSymbolAtLocation(match)) || writes.Aliases.Has(match.Text()) {
		return false
	}
	// Require a lookup keyed by the filter item itself. A property of an
	// arbitrary record can repeat or have a small, fixed set of values.
	sides := findKeySides(call)
	return sides != nil && ast.IsIdentifier(sides.Probe) && keyBinding(context, sides.Probe) == parameters[0] &&
		unboundedFilterArrays(call, filter, scope, context)
}

// A discriminator selects a subset, then a second filter probes it for every
// original record. A different field must supply the lookup key.
func searchesFilteredSubset(call, owner, filter *ast.Node, context *rule.Context) bool {
	test := call.Parent
	if !ast.IsPrefixUnaryExpression(test) || test.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	if ast.IsPrefixUnaryExpression(test.Parent) && test.Parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		test = test.Parent
	}
	block := filter.Parent.Parent
	if firstLookupBinding(owner.Body(), test) == nil || !ast.IsBlock(block) || !ast.IsFunctionLike(block.Parent) {
		return false
	}
	typeChecker := context.Checker
	rows, subset := filter.Expression().Expression(), call.Expression().Expression()
	if !ast.IsIdentifier(rows) || !ast.IsIdentifier(subset) {
		return false
	}
	selection := sharedmisc.ConstInitializer(subset, typeChecker)
	selectRow := partitionCallback(selection, "filter")
	findRow := partitionCallback(call, "find")
	if selectRow == nil || findRow == nil || !ast.IsBinaryExpression(selectRow.Body()) ||
		!ast.IsIdentifier(selection.Expression().Expression()) ||
		typeChecker.GetSymbolAtLocation(selection.Expression().Expression()) != typeChecker.GetSymbolAtLocation(rows) {
		return false
	}
	condition := selectRow.Body().AsBinaryExpression()
	group := partitionField(condition.Left, selectRow, typeChecker)
	if group == "" || condition.OperatorToken.Kind != ast.KindExclamationEqualsEqualsToken || !ast.IsStringLiteral(condition.Right) {
		return false
	}
	sides := findKeySides(call)
	if sides == nil {
		return false
	}
	key := partitionField(sides.Item, findRow, typeChecker)
	if key == "" || key == group || key != partitionField(sides.Probe, owner, typeChecker) {
		return false
	}
	if !adjacentSubsetFilters(rows, selection, filter, block, typeChecker) {
		return false
	}
	for _, value := range []*ast.Node{rows, subset, tsx.Parameters(owner)[0].Name()} {
		if collections.MayChange(typeChecker.GetSymbolAtLocation(value), owner, typeChecker) || collections.WrittenBindings(owner, typeChecker).Aliases.Has(value.Text()) {
			return false
		}
	}
	return true
}

func adjacentSubsetFilters(rows, selection, filter, block *ast.Node, typeChecker *checker.Checker) bool {
	statements := tsx.Statements(block)
	count := len(statements)
	if count < 2 || statements[count-1] != filter.Parent ||
		tsx.FindAncestor(selection, ast.IsVariableStatement) != statements[count-2] ||
		len(statements[count-2].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		!collections.IsStandardArrayCall(selection, typeChecker) ||
		collections.ArraySizeBound(rows, typeChecker, 0, true) <= collections.SmallLiteralLimit {
		return false
	}
	// Accept an untouched input parameter or a local array populated by a loop.
	binding := astkit.ValueDeclaration(rows, typeChecker)
	if binding == nil {
		return false
	}
	if ast.IsParameterDeclaration(binding) {
		return binding.Parent == block.Parent && count == 2 && binding.Initializer() == nil
	}
	seed := sharedmisc.ConstInitializer(rows, typeChecker)
	if count < 3 || !ast.IsForOfStatement(statements[count-3]) || seed == nil || !ast.IsArrayLiteralExpression(seed) || len(seed.Elements()) != 0 {
		return false
	}
	loop := statements[count-3]
	if collections.ArraySizeBound(loop.Expression(), typeChecker, 0, true) <= collections.SmallLiteralLimit {
		return false
	}
	// A length guard, a reset or an escaping alias can keep the result small
	// even if an individual write uses a key from the current row.
	references := coresyntaxast.ReferencesOf(rows, loop, typeChecker)
	for _, reference := range references {
		access := reference.Parent
		if !ast.IsElementAccessExpression(access) || access.Expression() != reference || !ast.IsBinaryExpression(access.Parent) {
			return false
		}
		write := access.Parent.AsBinaryExpression()
		if write.OperatorToken.Kind != ast.KindEqualsToken || write.Left != access ||
			!subsetRowIndex(access.AsElementAccessExpression().ArgumentExpression, loop, typeChecker) {
			return false
		}
	}
	return len(references) > 0
}

func unboundedFilterArrays(call, filter, scope *ast.Node, context *rule.Context) bool {
	receiver := callsyntax.SkipOuterExpressions(call.Expression().Expression())
	input := callsyntax.SkipOuterExpressions(filter.Expression().Expression())
	if !independentLookupInputs(context, receiver, input) || !stableLookupParameters(receiver, input, scope, context) {
		return false
	}
	for _, array := range []*ast.Node{receiver, input} {
		parameter := astkit.ValueDeclaration(array, context.Checker)
		if parameter.Initializer() != nil || hasShortListCallers(array, context) {
			return false
		}
	}
	return true
}

func startsWithFilter(body, filter *ast.Node) bool {
	if body == nil {
		return false
	}
	result := sharedmisc.OutermostExpression(filter)
	if !ast.IsBlock(body) {
		return body == result
	}
	statements := tsx.Statements(body)
	return firstLookupBinding(body, filter) != nil ||
		len(statements) > 0 && ast.IsReturnStatement(statements[0]) && statements[0].Expression() == result
}

// Tree builders probe the same input once per non-root record. Require the
// found parent to receive that record, not just an arbitrary self-lookup.
func buildsParentTree(call, owner, iteration *ast.Node, context *rule.Context) bool {
	parameters := tsx.Parameters(owner)
	if len(parameters) != 1 || !ast.IsIdentifier(parameters[0].Name()) || collections.SyncCallback(owner) == nil ||
		len(tsx.Arguments(iteration)) != 1 || !collections.IsStandardArrayCall(iteration, context.Checker) {
		return false
	}
	lookup := tsx.Parent(call)
	if !ast.IsConditionalExpression(lookup) || lookup.AsConditionalExpression().WhenTrue != call ||
		lookup.AsConditionalExpression().WhenFalse.Kind != ast.KindNullKeyword {
		return false
	}
	parent := firstLookupBinding(owner.Body(), lookup)
	sides := findKeySides(call)
	guard := lookup.AsConditionalExpression().Condition
	if parent == nil || sides == nil || !ast.IsPropertyAccessExpression(guard) || !ast.IsPropertyAccessExpression(sides.Probe) ||
		!ast.IsIdentifier(sides.Item.Expression()) || !ast.IsIdentifier(sides.Probe.Expression()) || !ast.IsIdentifier(guard.Expression()) ||
		guard.Name().Text() != sides.Probe.Name().Text() || sides.Item.Name().Text() == sides.Probe.Name().Text() ||
		keyBinding(context, guard) != parameters[0] || keyBinding(context, sides.Probe) != parameters[0] {
		return false
	}
	input, receiver := iteration.Expression().Expression(), call.Expression().Expression()
	scope := tsx.FindAncestor(iteration, ast.IsFunctionLike)
	if scope == nil || !ast.IsIdentifier(input) || !ast.IsIdentifier(receiver) ||
		astkit.ValueDeclaration(input, context.Checker) != astkit.ValueDeclaration(receiver, context.Checker) ||
		!stableLookupParameters(receiver, input, scope, context) {
		return false
	}
	// Only allow empty output lists before traversal. Even a declaration
	// can enforce a size cap by throwing from its initializer.
	statement := tsx.Parent(iteration)
	if !ast.IsExpressionStatement(statement) || tsx.Parent(statement) != scope.Body() {
		return false
	}
	for _, preceding := range tsx.Statements(scope.Body()) {
		if preceding == statement {
			break
		}
		if !ast.IsVariableStatement(preceding) {
			return false
		}
		list := preceding.AsVariableStatement().DeclarationList.AsVariableDeclarationList()
		for _, declaration := range list.Declarations.Nodes {
			initial := declaration.Initializer()
			if initial == nil || !ast.IsArrayLiteralExpression(initial) || len(initial.Elements()) != 0 {
				return false
			}
		}
	}
	return attachesChild(owner, parent, parameters[0], sides, context) && !hasShortListCallers(input, context)
}

func attachesChild(owner, parent, child *ast.Node, sides *model.FindKeySides, context *rule.Context) bool {
	attached, uncertain := false, false
	tsx.ForEachDescendant(owner.Body(), func(node *ast.Node) {
		if ast.IsDeleteExpression(node) || ast.IsAssignmentTarget(node) && (!ast.IsPropertyAccessExpression(node) ||
			node.Name().Text() == sides.Item.Name().Text() || node.Name().Text() == sides.Probe.Name().Text()) {
			uncertain = true
		}
		if !ast.IsCallExpression(node) {
			return
		}
		method := node.Expression()
		if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "find" && method.Name().Text() != "push" {
			uncertain = true
			return
		}
		list, args := method.Expression(), tsx.Arguments(node)
		if method.Name().Text() == "push" && ast.IsPropertyAccessExpression(list) && ast.IsIdentifier(list.Expression()) &&
			astkit.ValueDeclaration(list.Expression(), context.Checker) == tsx.Parent(parent) &&
			len(args) == 1 && ast.IsIdentifier(args[0]) && keyBinding(context, args[0]) == child &&
			tsx.FindAncestor(node, ast.IsFunctionLike) == owner {
			attached = true
		}
	})
	return attached && !uncertain
}

// A returned map over two caller-supplied arrays has no internal size limit.
// Require a direct projection so short-circuit searches or guarded calls don't qualify.
func projectsLookupInputs(call model.MethodCall, owner model.RepeatOwner, context *rule.Context) bool {
	if ast.IsForOfStatement(owner) {
		return joinsRecordArrays(call, owner, context)
	}
	if !ast.IsArrowFunction(owner) {
		return false
	}
	mapping := tsx.Parent(sharedmisc.OutermostExpression(owner))
	if !ast.IsCallExpression(mapping) || !ast.IsPropertyAccessExpression(mapping.Expression()) {
		return false
	}
	if mapping.Expression().Name().Text() == "sort" {
		return pairedSortLookups(call, owner, mapping, context)
	}
	if mapping.Expression().Name().Text() == "filter" {
		return filterStartsWithLookup(call, owner, mapping, context)
	}
	if mapping.Expression().Name().Text() == "forEach" {
		return buildsParentTree(call, owner, mapping, context)
	}
	if mapping.Expression().Name().Text() != "map" {
		return false
	}
	result := sharedmisc.OutermostExpression(mapping)
	parent := tsx.Parent(result)
	if !ast.IsReturnStatement(parent) && !(ast.IsArrowFunction(parent) && parent.Body() == result) {
		return false
	}
	projection := owner.Body()
	if ast.IsBlock(projection) {
		statements := tsx.Statements(projection)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
			return false
		}
		projection = statements[0].Expression()
	}
	for current := call; current != projection; current = tsx.Parent(current) {
		switch tsx.Parent(current).Kind {
		case ast.KindParenthesizedExpression, ast.KindPropertyAccessExpression, ast.KindPropertyAssignment, ast.KindObjectLiteralExpression,
			ast.KindNonNullExpression, ast.KindAsExpression, ast.KindSatisfiesExpression, ast.KindTypeAssertionExpression:
		default:
			return false
		}
	}
	iteration := collections.IterationInput(owner)
	receiver := tsx.Unreparse(call.Expression().Expression())
	return independentLookupInputs(context, receiver, iteration) && !startsAsShortList(callsyntax.SkipOuterExpressions(receiver), context.Checker) &&
		collections.IsStandardArrayCall(mapping, context.Checker) &&
		context.Checker.IsArrayType(context.Checker.GetTypeAtLocation(iteration)) &&
		context.Checker.IsArrayType(context.Checker.GetTypeAtLocation(receiver))
}

var recordReadPattern = jsre.MustCompile(`^(?:find|findAll|findBy|findMany|findAndCount|list|list[A-Z]\w*s)$`, "")

// Query options that cap the number of rows keep the searched array short.
var rowLimitOptions = []string{"take", "limit", "first", "top", "pageSize", "perPage", "per_page", "maxResults", "count", "size", "$limit"}

// A filter on one of these by a single value matches at most one row.
var primaryKeyNames = map[string]bool{"id": true, "_id": true, "uuid": true}

// Whether a query argument can hold the result to a few rows: a row cap, or a filter on one primary key. Options
// this cannot read, such as a parameter or a function result, count when their type declares a cap.
func boundsRows(argument *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if depth >= collections.MaxBoundDepth {
		return false
	}
	options := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if ast.IsIdentifier(options) {
		declaration := astkit.ValueDeclaration(options, typeChecker)
		if declaration != nil && ast.IsVariableDeclaration(declaration) && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 &&
			declaration.Initializer() != nil && ast.IsObjectLiteralExpression(ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)) {
			return boundsRows(declaration.Initializer(), typeChecker, depth+1)
		}
	}
	if !ast.IsObjectLiteralExpression(options) {
		return declaresRowCap(options, typeChecker)
	}
	return slices.ContainsFunc(options.Properties(), func(property *ast.Node) bool {
		if ast.IsSpreadAssignment(property) {
			return boundsRows(property.Expression(), typeChecker, depth+1)
		}
		name := property.Name()
		if name == nil || !ast.IsIdentifier(name) && !ast.IsStringLiteral(name) {
			return false
		}
		if slices.Contains(rowLimitOptions, name.Text()) {
			return true
		}
		var value *ast.Node
		if ast.IsPropertyAssignment(property) {
			value = property.Initializer()
		} else if ast.IsShorthandPropertyAssignment(property) {
			value = name
		}
		if value == nil {
			return false
		}
		if primaryKeyNames[name.Text()] {
			return isSingleValue(value, typeChecker)
		}
		literal := ast.SkipOuterExpressions(value, ast.OEKAll)
		// A relation filter such as `{ owner: { id } }` under `where` still matches many rows, so only nested option
		// objects and `where` itself are followed.
		return (name.Text() == "where" || name.Text() == "options") && boundsRows(literal, typeChecker, depth+1)
	})
}

// An array, a set of ids or an operator object such as `{ $in: ids }` can match many rows.
func isSingleValue(value *ast.Node, typeChecker *checker.Checker) bool {
	return !slices.ContainsFunc(collections.TypeParts(typeChecker.GetTypeAtLocation(value)), func(part *checker.Type) bool {
		return part.Flags()&checker.TypeFlagsObject != 0
	})
}

func declaresRowCap(options *ast.Node, typeChecker *checker.Checker) bool {
	optionsType := typeChecker.GetTypeAtLocation(options)
	return slices.ContainsFunc(collections.TypeParts(optionsType), func(part *checker.Type) bool {
		return part.Flags()&checker.TypeFlagsObject != 0 && !typeChecker.IsArrayType(part) &&
			slices.ContainsFunc(rowLimitOptions, func(name string) bool { return typeChecker.GetPropertyOfType(part, name) != nil })
	})
}

// A const array spread preserves all queried rows. Do not follow transforms
// or arbitrary query chains, which can filter or page the table.
func searchesKnexTable(receiver, receiverValue *ast.Node, typeChecker *checker.Checker) bool {
	rows, initial := receiver, receiverValue
	if ast.IsArrayLiteralExpression(initial) {
		elements := initial.Elements()
		if len(elements) == 0 || !ast.IsSpreadElement(elements[0]) || !ast.IsIdentifier(elements[0].Expression()) {
			return false
		}
		rows = elements[0].Expression()
		initial = sharedmisc.ConstInitializer(rows, typeChecker)
	}
	if initial == nil || !ast.IsAwaitExpression(initial) {
		return false
	}
	from := initial.Expression()
	if !singleKnexArgument(from, "from") || tsx.Arguments(from)[0].Text() == "" {
		return false
	}
	selection := from.Expression().Expression()
	if !singleKnexArgument(selection, "select") || tsx.Arguments(selection)[0].Text() != "*" {
		return false
	}
	scope := knexParameterScope(selection.Expression().Expression(), typeChecker)
	if scope == nil || tsx.FindAncestor(initial, ast.IsFunctionLike) != scope {
		return false
	}
	// Check single use only after matching the query. An alias can truncate
	// the source before spreading it or the result before the lookup.
	if rows != receiver && (tsx.FindAncestor(receiverValue, ast.IsFunctionLike) != scope ||
		sharedmisc.SingleUseConstValue(rows, typeChecker, nil) != initial) {
		return false
	}
	return sharedmisc.SingleUseConstValue(receiver, typeChecker, nil) == receiverValue &&
		!collections.WrittenBindings(scope, typeChecker).Aliases.Has(receiver.Text())
}

func knexParameterScope(client *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(client) {
		return nil
	}
	parameter := astkit.ValueDeclaration(client, typeChecker)
	if parameter == nil || parameter.Kind != ast.KindParameter || !ast.IsIdentifier(parameter.Name()) {
		return nil
	}
	typeNode := collections.DeclaredTypeNode(parameter)
	if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
		return nil
	}
	binding := coresyntaxast.ResolveImportedBinding(typeNode.AsTypeReferenceNode().TypeName, typeChecker, nil)
	if binding == nil || binding.Module != "knex" || binding.Exported == nil || *binding.Exported != "Knex" {
		return nil
	}
	if collections.MayChangeBefore(typeChecker.GetSymbolAtLocation(client), parameter.Parent, client.Pos(), typeChecker) {
		return nil
	}
	return parameter.Parent
}

func singleKnexArgument(call *ast.Node, method string) bool {
	return ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) &&
		call.Expression().Name().Text() == method && len(tsx.Arguments(call)) == 1 && ast.IsStringLiteral(tsx.Arguments(call)[0])
}

// `const orders = await service.listOrders(filter)`: the searched array holds every stored record that
// matched, so its length follows the data rather than the code.
func searchesQueriedRecords(call model.MethodCall, context *rule.Context) bool {
	receiver := callsyntax.SkipOuterExpressions(call.Expression().Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	declaration := astkit.ValueDeclaration(receiver, context.Checker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	awaited := callsyntax.SkipOuterExpressions(declaration.Initializer())
	if ast.IsArrayLiteralExpression(awaited) {
		return searchesKnexTable(receiver, awaited, context.Checker)
	}
	if !ast.IsAwaitExpression(awaited) {
		return false
	}
	read := callsyntax.SkipOuterExpressions(awaited.Expression())
	if !ast.IsCallExpression(read) {
		return false
	}
	method := tsx.Unreparse(read.Expression())
	if ast.IsPropertyAccessExpression(method) && method.Name().Text() == "from" {
		return searchesKnexTable(receiver, awaited, context.Checker)
	}
	return ast.IsPropertyAccessExpression(method) && recordReadPattern.Test(method.Name().Text()) &&
		!slices.ContainsFunc(tsx.Arguments(read), func(argument *ast.Node) bool { return boundsRows(argument, context.Checker, 0) })
}

func CheckFind(call model.MethodCall, context *rule.Context) {
	found := findComparison(call)
	if found == nil {
		return
	}
	proofOnly := context.Scan.ProofOnly(findRuleID)
	var projectedOwner *ast.Node
	reverse := searchesMappedReferences(call, context)
	queried := false
	if proofOnly && !reverse {
		if call.Expression().Name().Text() != "find" {
			return
		}
		// A direct projection cannot cross a function boundary. Rule out other
		// shapes before tracing array provenance and scanning for writes.
		if queried = searchesQueriedRecords(call, context); !queried {
			projectedOwner = tsx.FindAncestor(call, func(node *ast.Node) bool {
				return ast.IsFunctionLike(node) || ast.IsForOfStatement(node)
			})
			if projectedOwner == nil || !projectsLookupInputs(call, projectedOwner, context) {
				return
			}
		}
	}
	owner := collections.ReusableArrayOwner(call, context.Checker)
	if owner == nil || findExitsLoop(call, owner) || projectedOwner != nil && projectedOwner != owner {
		return
	}
	comparison := found.Comparison.AsBinaryExpression()
	operands := [2]*ast.Node{tsx.Unreparse(comparison.Left), tsx.Unreparse(comparison.Right)}
	projections := [2]*ast.Node{objectIdProjection(operands[0], context), objectIdProjection(operands[1], context)}
	var bindings [2]*ast.Node
	for index, operand := range operands {
		if projections[index] != nil {
			operand = projections[index]
		}
		bindings[index] = keyBinding(context, operand)
	}
	if !slices.Contains(bindings[:], found.InnerBinding) {
		return
	}
	var outerBindings []*ast.Node
	if ast.IsFunctionLike(owner) {
		parameters := tsx.Parameters(owner)
		outerBindings = parameters[:min(2, len(parameters))]
	} else if ast.IsForOfStatement(owner) && ast.IsVariableDeclarationList(owner.Initializer()) {
		outerBindings = owner.Initializer().AsVariableDeclarationList().Declarations.Nodes
	}
	if !slices.ContainsFunc(outerBindings, func(binding *ast.Node) bool { return slices.Contains(bindings[:], binding) }) {
		return
	}
	method := call.Expression().Name().Text()
	// The find details describe a row lookup; a findIndex lookup needs a Map to the index, so it is left manual.
	var details *rule.Object
	if method == "find" && !reverse {
		details = findDetails(call, projections, context)
	}
	contextReason := findReviewReason(call, owner, projections, context)
	domain := ormprisma.LoopDomainLoopDomain(call, context)
	reviewReason, confirmed := findCollectionEvidence(contextReason, domain, func() collectionanalysis.CollectionSize {
		return ormprisma.CollectionProvenance(tsx.Unreparse(call.Expression().Expression()), context).Size
	})
	// Evidence alone decides confirmation; settings withdraw it when a contextual reason survives.
	if confirmed != nil {
		details = rule.NewObject().Assign(details).Assign(confirmed)
	}
	if reviewReason == "" && method == "find" && (reverse || queried || projectedOwner != nil ||
		!proofOnly && (searchesQueriedRecords(call, context) || projectsLookupInputs(call, owner, context))) {
		details = rule.NewObject().Assign(details).Set("confidence", "confirmed").Set("confidenceReason", evidence.RepeatedSearch)
	} else if proofOnly {
		return
	}
	context.Report(call.Expression().Name(), "array-repeated-find", fmt.Sprintf("Each item can rescan the lookup array with %s(), so cost grows with items times rows. Build `const byKey = new Map()` once (first match wins) and call `byKey.get(key)`; keep the original key-equality semantics.", method), reviewReason, details)
}
