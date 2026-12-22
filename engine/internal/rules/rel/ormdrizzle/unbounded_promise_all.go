// Port of lib/performance/request/unbounded-promise-all.ts.

package ormdrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormcartesian2"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestwebhook"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var chunkOrBatchName = jsre.MustCompile(`(?:chunk|batch)`, "i")

func isChunkingLoop(loopNode *ast.Node) bool {
	if !coresyntaxast.IsLoopStatement(loopNode) {
		return false
	}
	return requestsql.ContainsMatchingNode(
		loopNode,
		func(node *ast.Node) bool {
			return (ast.IsPropertyAccessExpression(node) && node.Name().Text() == "slice") ||
				(ast.IsIdentifier(node) && chunkOrBatchName.Test(node.Text()))
		},
		false,
	)
}

var dbQueryMethods = map[string]bool{
	"query":             true,
	"execute":           true,
	"findUnique":        true,
	"findUniqueOrThrow": true,
	"findFirst":         true,
	"findFirstOrThrow":  true,
	"findMany":          true,
	"findOne":           true,
	"findById":          true,
}

func isDbQueryInMap(arg *ast.Node) bool {
	if !ast.IsCallExpression(arg) || !ast.IsPropertyAccessExpression(tsx.Unreparse(arg.Expression())) {
		return false
	}
	if tsx.Unreparse(arg.Expression()).Name().Text() != "map" {
		return false
	}
	return requestsql.ContainsMatchingNode(
		arg,
		func(node *ast.Node) bool {
			return ast.IsCallExpression(node) &&
				ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) &&
				dbQueryMethods[tsx.Unreparse(node.Expression()).Name().Text()]
		},
		false,
	)
}

func pushesSettledBatch(reference *ast.Node, typeChecker *checker.Checker) bool {
	member := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()) != reference || member.Name().Text() != "push" {
		return false
	}
	call := tsx.Parent(member)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != member || len(tsx.Arguments(call)) != 1 {
		return false
	}
	argument := tsx.Arguments(call)[0]
	if !ast.IsSpreadElement(argument) {
		return false
	}
	batch := sharedmisc.UnwrapExpression(argument.Expression())
	awaited := batch
	if ast.IsIdentifier(batch) {
		awaited = requestsql.SingleUseConstSource(batch, typeChecker)
	}
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return false
	}
	aggregate := sharedmisc.UnwrapExpression(awaited.Expression())
	return ast.IsCallExpression(aggregate) && requestsql.IsGlobalMethodCall(aggregate, "Promise", "all", typeChecker)
}

// awaitsLocalSettledBatches: a helper-local accumulator can prove settlement even when dependency types are
// unavailable.
func awaitsLocalSettledBatches(source *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	call := sharedmisc.UnwrapExpression(source)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsIdentifier(callee) {
		return false
	}
	symbol := requestsql.ValueSymbol(callee, typeChecker)
	var helper *ast.Node
	if symbol != nil {
		helper = symbol.ValueDeclaration
	}
	file := ast.GetSourceFileOfNode(call)
	if helper == nil || !ast.IsFunctionDeclaration(helper) || helper.Body() == nil || ast.GetSourceFileOfNode(helper) != file {
		return false
	}
	sameName, _ := identifiersIn(file.AsNode(), context).Get(callee.Text())
	for _, node := range sameName {
		if ast.IsAssignmentTarget(node) && requestsql.ValueSymbol(node, typeChecker) == symbol {
			return false
		}
	}
	statements := tsx.Statements(helper.Body())
	if len(statements) == 0 {
		return false
	}
	returned := statements[len(statements)-1]
	if !ast.IsReturnStatement(returned) || returned.Expression() == nil {
		return false
	}
	result := sharedmisc.UnwrapExpression(returned.Expression())
	if !ast.IsIdentifier(result) {
		return false
	}
	initial := requestsql.ConstSource(result, typeChecker)
	if initial == nil || !ast.IsArrayLiteralExpression(initial) || len(initial.Elements()) > 0 {
		return false
	}
	binding := requestsql.ValueSymbol(result, typeChecker)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	if tsx.FindAncestor(declaration, ast.IsFunctionLike) != helper {
		return false
	}
	if requestsql.ContainsMatchingNode(helper.Body(), func(node *ast.Node) bool { return ast.IsReturnStatement(node) && node != returned }, true) {
		return false
	}
	references, _ := identifiersIn(helper.Body(), context).Get(result.Text())
	matching := 0
	for _, reference := range references {
		if reference == declaration.Name() || reference == result || requestsql.ValueSymbol(reference, typeChecker) != binding {
			continue
		}
		matching++
		if !pushesSettledBatch(reference, typeChecker) {
			return false
		}
	}
	return matching > 0
}

func isAlreadyResolvedCollection(value *ast.Node, source *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	if !ast.IsIdentifier(value) {
		return false
	}
	if source == nil || !ast.IsAwaitExpression(source) {
		return false
	}
	array := typeChecker.GetTypeAtLocation(value)
	if !typeChecker.IsArrayType(array) {
		return false
	}
	items := typeArguments(array, typeChecker)
	if len(items) == 0 {
		return false
	}
	item := items[0]
	elementTypes := []*checker.Type{item}
	if item.IsUnion() {
		elementTypes = item.Types()
	}
	// An object with no declared then property can still hold a promise structurally.
	scalarElements := len(elementTypes) > 0
	for _, elementType := range elementTypes {
		if elementType.Flags()&requestwebhook.SCALAR_TYPE_FLAGS == 0 {
			scalarElements = false
			break
		}
	}
	return scalarElements || awaitsLocalSettledBatches(source.Expression(), context)
}

// transformChainRoot is the receiver a chain of size-preserving transforms starts from: `items` in
// `items.filter(f).map(g)`.
func transformChainRoot(collection *ast.Node) *ast.Node {
	value := collection
	for ast.IsCallExpression(value) {
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
		if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
			break
		}
		method, ok := coresyntaxast.StaticMemberName(callee)
		if !ok || method == "flatMap" || (!requestwebhook.COLLECTION_TRANSFORMS[method] && method != "slice") {
			break
		}
		value = sharedmisc.UnwrapExpression(callee.Expression())
	}
	return value
}

// transformsSmallCollection: a single-use const can hold any helper's result, so the alias stays reported unless its
// transforms start from a provably small collection, as the inline spelling of a literal does.
func transformsSmallCollection(source *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(source)
	if !ast.IsCallExpression(value) {
		return false
	}
	root := transformChainRoot(value)
	if ast.IsArrayLiteralExpression(root) {
		for _, element := range root.Elements() {
			if ast.IsSpreadElement(element) {
				return false
			}
		}
		return true
	}
	return requestwebhook.HasDeclaredReadonlyTupleBound(root, typeChecker, 0) ||
		(ast.IsIdentifier(root) && requestwebhook.IsSmallLiteralWithFixedPushes(root, typeChecker))
}

func promiseAllMessage(input *ast.Node, typeChecker *checker.Checker, settled bool) string {
	if settled {
		return "Promise.allSettled runs over an unbounded collection without a concurrency limit, risking memory spikes or downstream saturation."
	}
	// A mutable initializer can guide the message, never establish a batch size or concurrency bound.
	if ast.IsIdentifier(input) {
		if symbol := requestsql.ValueSymbol(input, typeChecker); symbol != nil && symbol.ValueDeclaration != nil &&
			ast.IsVariableDeclaration(symbol.ValueDeclaration) {
			initial := sharedmisc.UnwrapExpression(symbol.ValueDeclaration.Initializer())
			if initial != nil && ast.IsArrayLiteralExpression(initial) {
				return "Promise.all waits on a batch with no clear size limit. Check concurrency where work starts. Even a queue that limits concurrency can retain a pending promise per item and exhaust memory."
			}
		}
	}
	coverage := requestwebhook.SharedSemaphoreCoverage(input, typeChecker)
	if coverage == requestwebhook.SemaphoreCoverageMapper {
		return "The semaphore limits concurrent work. Mapping the collection still creates one promise per item before awaiting Promise.all."
	}
	if coverage == requestwebhook.SemaphoreCoverageTry {
		return "The mapper acquires a shared semaphore before starting work. Check whether the catch handler starts additional work without a concurrency limit. Mapping still creates one promise per item."
	}
	return "Promise.all runs over an unbounded collection without a concurrency limit, risking memory spikes or downstream saturation."
}

// waitsForExistingBatch: a guarded join on an existing field can drain work that started elsewhere. Keep a review note
// because this site alone cannot establish its producer's limit.
func waitsForExistingBatch(call *ast.Node, arg *ast.Node, context *rule.Context) bool {
	awaited := tsx.Parent(call)
	if !ast.IsPropertyAccessExpression(arg) || !ast.IsIdentifier(tsx.Unreparse(arg.Expression())) ||
		!ast.IsAwaitExpression(awaited) || !ast.IsExpressionStatement(tsx.Parent(awaited)) {
		return false
	}
	statement := tsx.Parent(awaited)
	branch := statement
	if ast.IsBlock(tsx.Parent(statement)) && len(tsx.Statements(tsx.Parent(statement))) == 1 {
		branch = tsx.Parent(statement)
	}
	guard := tsx.Parent(branch)
	if !ast.IsIfStatement(guard) || guard.AsIfStatement().ThenStatement != branch {
		return false
	}
	owner := tsx.FindAncestor(call, ast.IsFunctionLike)
	if owner == nil {
		return false
	}
	argReceiver := tsx.Unreparse(arg.Expression())
	if requestsql.ContainsMatchingNode(
		owner,
		func(node *ast.Node) bool {
			return ast.IsPropertyAccessExpression(node) &&
				node.Pos() < guard.Pos() &&
				node.Name().Text() == arg.Name().Text() &&
				context.NodeText(tsx.Unreparse(node.Expression())) == context.NodeText(argReceiver)
		},
		true,
	) {
		return false
	}
	test := guard.Expression()
	field := test
	if ast.IsPropertyAccessExpression(test) && (test.Name().Text() == "size" || test.Name().Text() == "length") {
		field = test.Expression()
	}
	return ast.IsPropertyAccessExpression(field) &&
		ast.IsIdentifier(tsx.Unreparse(field.Expression())) &&
		tsx.Unreparse(field.Expression()).Text() == argReceiver.Text() &&
		field.Name().Text() == arg.Name().Text()
}

var elementMappers = map[string]bool{"map": true, "flatMap": true}
var provenUnboundedSources = map[collectionanalysis.CollectionSource]bool{
	collectionanalysis.CollectionSourceDatabase: true,
	collectionanalysis.CollectionSourceRequest:  true,
}

// mappedCollection is `rows.map(async (row) => ...)`: the collection and the callback that makes one element per item;
// nils where TypeScript returns undefined.
func mappedCollection(input *ast.Node) (collection *ast.Node, mapper *ast.Node) {
	call := sharedmisc.UnwrapExpression(input)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return nil, nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !elementMappers[callee.Name().Text()] {
		return nil, nil
	}
	mapper = sharedmisc.UnwrapExpression(astkit.RawArgument(call, 0))
	if mapper == nil || (!ast.IsArrowFunction(mapper) && !ast.IsFunctionExpression(mapper)) {
		return nil, nil
	}
	return callee.Expression(), mapper
}

func isSettledValue(call *ast.Node, typeChecker *checker.Checker) bool {
	for _, method := range []string{"resolve", "reject"} {
		if requestsql.IsGlobalMethodCall(call, "Promise", method, typeChecker) {
			return true
		}
	}
	return false
}

// startsAsyncWork: every element starts async work: by type, the callback returns a thenable and calls something that
// returns one, other than Promise.resolve or Promise.reject, on every path. An async callback that only computes a
// value does no I/O, and `(id, i) => (i < 3 ? send(id) : undefined)` starts work for three items only.
func startsAsyncWork(mapper *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	signatures := typeChecker.GetSignaturesOfType(typeChecker.GetTypeAtLocation(mapper), checker.SignatureKindCall)
	if len(signatures) == 0 {
		return false
	}
	for _, signature := range signatures {
		if !coresyntaxast.IsThenableType(typeChecker.GetReturnTypeOfSignature(signature), typeChecker) {
			return false
		}
	}
	return requestsql.ContainsMatchingNode(
		mapper.Body(),
		func(node *ast.Node) bool {
			return ast.IsCallExpression(node) && startsAsyncCall(node, typeChecker) && runsOnEveryPath(node, mapper, context)
		},
		true,
	)
}

var shortCircuitOperators = tsx.NewKindSet(
	ast.KindAmpersandAmpersandToken,
	ast.KindBarBarToken,
	ast.KindQuestionQuestionToken,
)

// isConditionalPart: whether one part of `parent` runs only on some executions, such as a branch, a short-circuited
// operand, a loop body or an optional call.
func isConditionalPart(node *ast.Node, parent *ast.Node) bool {
	if ast.IsConditionalExpression(parent) || ast.IsIfStatement(parent) {
		if ast.IsIfStatement(parent) {
			return node != parent.Expression()
		}
		return node != parent.AsConditionalExpression().Condition
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		return shortCircuitOperators.Has(binary.OperatorToken.Kind) && node == binary.Right
	}
	return ast.IsIterationStatement(parent, false) ||
		ast.IsCaseClause(parent) || ast.IsDefaultClause(parent) ||
		ast.IsCatchClause(parent) ||
		(ast.IsCallExpression(parent) && parent.QuestionDotToken() != nil)
}

// runsOnEveryPath: no branch, short circuit or earlier exit inside the mapper can skip `call`.
func runsOnEveryPath(call *ast.Node, mapper *ast.Node, context *rule.Context) bool {
	if call.QuestionDotToken() != nil {
		return false
	}
	for node := call; node != mapper.Body(); node = tsx.Parent(node) {
		if isConditionalPart(node, tsx.Parent(node)) {
			return false
		}
	}
	callStart := context.Start(call)
	exitsEarlier := func(node *ast.Node) bool {
		return (ast.IsReturnStatement(node) || ast.IsThrowStatement(node)) && node.End() <= callStart
	}
	return !requestsql.ContainsMatchingNode(mapper.Body(), exitsEarlier, true)
}

var sizeProperties = map[string]bool{"length": true, "size": true}
var unboundedPromiseAllComparisonOperators = tsx.NewKindSet(
	ast.KindLessThanToken,
	ast.KindLessThanEqualsToken,
	ast.KindGreaterThanToken,
	ast.KindGreaterThanEqualsToken,
	ast.KindEqualsEqualsToken,
	ast.KindEqualsEqualsEqualsToken,
	ast.KindExclamationEqualsToken,
	ast.KindExclamationEqualsEqualsToken,
)

// hasSizeGuardBefore: `if (ids.length > 5) return;`, `ids.length = 5` or `ids.splice(5)` before the batch: something
// checks or truncates the item count, so the analyzer cannot claim nothing limits it.
func hasSizeGuardBefore(collection *ast.Node, call *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	target := sharedmisc.UnwrapExpression(collection)
	owner := tsx.FindAncestor(tsx.Parent(call), ast.IsFunctionLike)
	if owner == nil {
		owner = ast.GetSourceFileOfNode(call).AsNode()
	}
	callStart := context.Start(call)
	isSameCollection := func(expression *ast.Node) bool {
		value := sharedmisc.UnwrapExpression(expression)
		if ast.IsIdentifier(value) && ast.IsIdentifier(target) {
			return requestsql.ValueSymbol(value, typeChecker) == requestsql.ValueSymbol(target, typeChecker)
		}
		return context.NodeText(value) == context.NodeText(target)
	}
	return requestsql.ContainsMatchingNode(owner, func(node *ast.Node) bool {
		if node.End() > callStart || !ast.IsPropertyAccessExpression(node) || !isSameCollection(node.Expression()) {
			return false
		}
		parent := tsx.Parent(node)
		if node.Name().Text() == "splice" {
			return ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == node
		}
		if !sizeProperties[node.Name().Text()] || !ast.IsBinaryExpression(parent) {
			return false
		}
		binary := parent.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		return unboundedPromiseAllComparisonOperators.Has(operator) || (operator == ast.KindEqualsToken && binary.Left == node)
	}, true)
}

func isProvenUnbounded(provenance *collectionanalysis.CollectionProvenance) bool {
	return provenance.Size == collectionanalysis.CollectionSizeLarge && provenance.Source != "" && provenUnboundedSources[provenance.Source]
}

func startsAsyncCall(expression *ast.Node, typeChecker *checker.Checker) bool {
	call := sharedmisc.UnwrapExpression(expression)
	return ast.IsCallExpression(call) &&
		!isSettledValue(call, typeChecker) &&
		coresyntaxast.IsThenableType(typeChecker.GetTypeAtLocation(call), typeChecker)
}

// pushedLoopProvenance: `for (const row of rows) promises.push(row.save())`: the provenance of the loops around every
// push into a local `const promises = []`, when each push starts async work; nil otherwise.
func pushedLoopProvenance(input *ast.Node, context *rule.Context) *collectionanalysis.CollectionProvenance {
	if !ast.IsIdentifier(input) {
		return nil
	}
	binding := requestsql.ValueSymbol(input, context.Checker)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	initial := sharedmisc.UnwrapExpression(declaration.Initializer())
	if !ast.IsArrayLiteralExpression(initial) || len(initial.Elements()) > 0 {
		return nil
	}
	owner := tsx.FindAncestor(declaration, ast.IsFunctionLike)
	pushes := []*ast.Node{}
	escapes := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && node != input && node != declaration.Name() {
			if requestsql.ValueSymbol(node, context.Checker) == binding {
				access := tsx.Parent(node)
				var call *ast.Node
				if access != nil {
					call = tsx.Parent(access)
				}
				if ast.IsPropertyAccessExpression(access) && access.Name().Text() == "push" && call != nil && ast.IsCallExpression(call) {
					pushes = append(pushes, call)
				} else {
					escapes = true
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	if owner != nil {
		visit(owner)
	} else {
		visit(ast.GetSourceFileOfNode(declaration).AsNode())
	}
	if escapes || len(pushes) == 0 {
		return nil
	}
	for _, push := range pushes {
		arguments := tsx.Arguments(push)
		if len(arguments) != 1 || !startsAsyncCall(arguments[0], context.Checker) {
			return nil
		}
	}
	domains := make([]collectionanalysis.CollectionProvenance, 0, len(pushes))
	for _, push := range pushes {
		domains = append(domains, ormprisma.LoopDomainProvenance(push, context))
	}
	for index := range domains {
		if !isProvenUnbounded(&domains[index]) {
			return nil
		}
	}
	return &domains[0]
}

// confirmedFanOut is confirmed only when the input maps database rows or request input, which nothing caps, and each
// element does I/O; nil where TypeScript returns undefined.
func confirmedFanOut(input *ast.Node, call *ast.Node, context *rule.Context) *rule.Object {
	collection, mapper := mappedCollection(input)
	if mapper != nil && hasSizeGuardBefore(collection, call, context) {
		return nil
	}
	var provenance *collectionanalysis.CollectionProvenance
	if mapper != nil && startsAsyncWork(mapper, context) {
		traced := ormprisma.CollectionProvenance(collection, context)
		provenance = &traced
	} else {
		provenance = pushedLoopProvenance(input, context)
	}
	if provenance == nil || !isProvenUnbounded(provenance) {
		return nil
	}
	return rule.NewObject().
		Set("confidence", "confirmed").
		Set("confidenceReason", "Every item of the "+provenance.Reason+" starts async work at once, and nothing limits the number of items.")
}

// CheckUnboundedPromiseAll: cliReason is nil when the TS argument is undefined.
func CheckUnboundedPromiseAll(call *ast.Node, context *rule.Context, cliReason *string) {
	typeChecker := context.Checker
	settled := requestsql.IsGlobalMethodCall(call, "Promise", "allSettled", typeChecker)
	if (!settled && !requestsql.IsGlobalMethodCall(call, "Promise", "all", typeChecker)) || len(tsx.Arguments(call)) == 0 {
		return
	}
	arg := requestwebhook.PromiseAllInput(tsx.Arguments(call)[0])
	if ast.IsArrayLiteralExpression(arg) || requestwebhook.HasDeclaredReadonlyTupleBound(arg, typeChecker, 0) {
		return
	}
	var singleUseSource *ast.Node
	if ast.IsIdentifier(arg) {
		singleUseSource = requestsql.SingleUseConstSource(arg, typeChecker)
	}
	if isAlreadyResolvedCollection(arg, singleUseSource, context) {
		return
	}
	if ast.IsIdentifier(arg) &&
		(requestwebhook.IsFreshLiteralAlias(arg, typeChecker) ||
			requestwebhook.DirectlyTruncatedBeforeUse(arg, typeChecker) ||
			requestwebhook.IsSmallLiteralWithFixedPushes(arg, typeChecker) ||
			requestwebhook.IsLoopBoundedBatch(arg, typeChecker)) {
		return
	}
	if loop := requestsql.EnclosingLoop(call); loop != nil && isChunkingLoop(loop) {
		return
	}
	schedulerInput := arg
	if !settled && singleUseSource != nil {
		schedulerInput = singleUseSource
	}
	task := requestwebhook.MappedTask(schedulerInput, typeChecker)
	if settled {
		if task == nil || !ormcartesian2.HasPromiseType(typeChecker.GetTypeAtLocation(task), typeChecker) {
			return
		}
		for _, argument := range tsx.Arguments(task) {
			if ormcartesian2.HasPromiseType(typeChecker.GetTypeAtLocation(argument), typeChecker) {
				return
			}
		}
	}
	if task != nil && requestwebhook.SchedulesLimitedWork(task, schedulerInput, typeChecker) {
		return
	}
	if isDbQueryInMap(arg) {
		return
	}
	if ast.IsCallExpression(arg) && !requestwebhook.IsUnboundedCollection(arg, typeChecker, 0, true) {
		return
	}
	if singleUseSource != nil && transformsSmallCollection(singleUseSource, typeChecker) {
		return
	}
	if ast.IsIdentifier(arg) {
		if measuredSource := requestwebhook.IsOnlyMeasured(arg, typeChecker); measuredSource != nil &&
			transformsSmallCollection(measuredSource, typeChecker) {
			return
		}
	}
	reason := ""
	if cliReason != nil {
		reason = *cliReason
	} else if configured, ok := requestwebhook.ConfiguredBatchReason(schedulerInput, typeChecker); ok {
		reason = configured
	} else if waitsForExistingBatch(call, arg, context) {
		reason = "This waits for a batch already stored on an object. Check concurrency where the work starts."
	} else if ormprisma.CollectionProvenance(arg, context).Size == collectionanalysis.CollectionSizeBounded {
		reason = collectionanalysis.BOUNDED_COLLECTION_REASON
	}
	message := promiseAllMessage(schedulerInput, typeChecker, settled)
	// Decided from the evidence alone; the settings keep a finding with a remaining reason contextual.
	details := arg
	if singleUseSource != nil {
		details = singleUseSource
	}
	context.Report(call, "unbounded-promise-all", message, reason, confirmedFanOut(details, call, context))
}
