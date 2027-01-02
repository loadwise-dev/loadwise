package collectionscollection

import (
	"slices"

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
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func emptySpreadSource(expression *ast.Node) bool {
	value := callsyntax.SkipOuterExpressions(expression)
	return (ast.IsArrayLiteralExpression(value) && !addsAnotherItem(value.Elements(), nil)) ||
		(ast.IsStringLiteralLike(value) && value.Text() == "")
}

func addsAnotherItem(elements []*ast.Node, copied *ast.Node) bool {
	return slices.ContainsFunc(elements, func(element *ast.Node) bool {
		return element != copied && (!ast.IsSpreadElement(element) || !emptySpreadSource(element.Expression()))
	})
}

// In [...acc, ...group.rows] both the group count and the number of rows per group can vary.
// A tuple, an untyped value or a spread from outside this iteration is weaker evidence.
func copiesNestedArray(input, copied, item *ast.Node, typeChecker *checker.Checker) bool {
	if item == nil || !ast.IsSpreadElement(copied) || !ast.IsArrayLiteralExpression(tsx.Parent(copied)) {
		return false
	}
	if ast.IsArrayLiteralExpression(input) && !slices.ContainsFunc(input.Elements(), ast.IsSpreadElement) {
		return false
	}
	isArray := func(value *ast.Node) bool {
		for _, part := range collections.TypeParts(typeChecker.GetTypeAtLocation(value)) {
			if !typeChecker.IsArrayType(part) {
				return false
			}
		}
		return true
	}
	return slices.ContainsFunc(tsx.Parent(copied).Elements(), func(element *ast.Node) bool {
		if element == copied || !ast.IsSpreadElement(element) {
			return false
		}
		value := callsyntax.SkipOuterExpressions(element.Expression())
		origin := value
		if ast.IsPropertyAccessExpression(value) {
			origin = callsyntax.SkipOuterExpressions(value.Expression())
		}
		if !ast.IsIdentifier(origin) {
			return false
		}
		binding := typeChecker.GetSymbolAtLocation(origin)
		return binding != nil && binding.ValueDeclaration == item &&
			!collections.WrittenBindings(tsx.Parent(item), typeChecker).Reassigned.Has(binding) &&
			isArray(value) && isArray(input)
	})
}

// concat flattens each array argument once. A nested empty array is still an item.
func concatArgumentAddsItems(argument *ast.Node) bool {
	if ast.IsSpreadElement(argument) {
		source := callsyntax.SkipOuterExpressions(argument.Expression())
		if ast.IsArrayLiteralExpression(source) {
			return slices.ContainsFunc(source.Elements(), concatArgumentAddsItems)
		}
		return !emptySpreadSource(source)
	}
	value := callsyntax.SkipOuterExpressions(argument)
	return !ast.IsArrayLiteralExpression(value) || addsAnotherItem(value.Elements(), nil)
}

// target.concat(...) that adds at least one item. Returns the copied receiver.
func growingConcat(result *ast.Node, isTarget func(*ast.Node) bool) *ast.Node {
	if !ast.IsCallExpression(result) {
		return nil
	}
	callee := callsyntax.SkipOuterExpressions(tsx.Unreparse(result.Expression()))
	method, known := coresyntaxast.StaticMemberName(callee)
	if !known || method != "concat" || ast.IsOptionalChain(result) || ast.IsOptionalChain(callee) {
		return nil
	}
	receiver := callsyntax.SkipOuterExpressions(callee.Expression())
	if isTarget(receiver) && slices.ContainsFunc(tsx.Arguments(result), concatArgumentAddsItems) {
		return receiver
	}
	return nil
}

func growingArrayCopy(result, target *ast.Node) bool {
	if ast.IsCallExpression(result) {
		return growingConcat(result, func(receiver *ast.Node) bool { return collections.SameIdentifier(receiver, target) }) != nil
	}
	if !ast.IsArrayLiteralExpression(result) {
		return false
	}
	for _, element := range result.Elements() {
		if !ast.IsSpreadElement(element) {
			continue
		}
		value := callsyntax.SkipOuterExpressions(element.Expression())
		if ast.IsIdentifier(value) && value.Text() == target.Text() {
			return addsAnotherItem(result.Elements(), element)
		}
	}
	return false
}

func smallKeyDomain(expression *ast.Node, typeChecker *checker.Checker) bool {
	alternatives := collections.TypeParts(typeChecker.GetTypeAtLocation(expression))
	if len(alternatives) > collections.SmallLiteralLimit {
		return false
	}
	const smallKeyFlags = checker.TypeFlagsLiteral | checker.TypeFlagsUniqueESSymbol | checker.TypeFlagsNull | checker.TypeFlagsUndefined
	for _, alternative := range alternatives {
		if alternative.Flags()&smallKeyFlags == 0 {
			return false
		}
	}
	return true
}

// A computed key that can differ between steps grows the object. Fixed keys only overwrite.
func addsDynamicKey(properties []*ast.Node, varies func(*ast.Node) bool, typeChecker *checker.Checker) bool {
	return slices.ContainsFunc(properties, func(property *ast.Node) bool {
		name := property.Name()
		if name == nil || !ast.IsComputedPropertyName(name) {
			return false
		}
		expression := tsx.Unreparse(name.Expression())
		return varies(expression) && !smallKeyDomain(expression, typeChecker)
	})
}

// Object.assign({}, target, { ... }) copies the target into a fresh object just like a spread does.
func objectAssignCopy(result *ast.Node, isTarget func(*ast.Node) bool, typeChecker *checker.Checker) *model.ObjectAssignCopy {
	if !ast.IsCallExpression(result) || ast.IsOptionalChain(result) {
		return nil
	}
	arguments := tsx.Arguments(result)
	if len(arguments) < 2 {
		return nil
	}
	fresh := callsyntax.SkipOuterExpressions(arguments[0])
	copied := callsyntax.SkipOuterExpressions(arguments[1])
	if !ast.IsObjectLiteralExpression(fresh) || len(fresh.Properties()) > 0 || !isTarget(copied) {
		return nil
	}
	added := arguments[2:]
	if len(added) == 0 {
		return nil
	}
	var properties []*ast.Node
	for _, argument := range added {
		literal := callsyntax.SkipOuterExpressions(argument)
		if !ast.IsObjectLiteralExpression(literal) {
			return nil
		}
		properties = append(properties, literal.Properties()...)
	}
	if !collections.IsObjectAssign(result, typeChecker) {
		return nil
	}
	return &model.ObjectAssignCopy{Copied: copied, Properties: properties}
}

// Only bindings declared inside the loop or callback can hold a different key on each step.
func usesBindingWithin(expression, owner *ast.Node, typeChecker *checker.Checker) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) {
			binding := astkit.ValueDeclaration(node, typeChecker)
			if binding != nil && ast.GetSourceFileOfNode(binding) == ast.GetSourceFileOfNode(owner) &&
				binding.Pos() >= owner.Pos() && binding.End() <= owner.End() {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(expression)
}

func growingObjectCopy(result, target *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	isTarget := func(expression *ast.Node) bool {
		return collections.SameIdentifier(callsyntax.SkipOuterExpressions(expression), target)
	}
	varies := func(expression *ast.Node) bool { return usesBindingWithin(expression, owner, typeChecker) }
	if ast.IsObjectLiteralExpression(result) {
		copied := slices.ContainsFunc(result.Properties(), func(property *ast.Node) bool {
			return ast.IsSpreadAssignment(property) && isTarget(property.Expression())
		})
		return copied && addsDynamicKey(result.Properties(), varies, typeChecker)
	}
	assigned := objectAssignCopy(result, isTarget, typeChecker)
	return assigned != nil && addsDynamicKey(assigned.Properties, varies, typeChecker)
}

// Returning from a callback such as forEach ends only the current invocation. Predicate
// methods can stop on its return value, so keep their existing conservative treatment.
func continuingCallbacks(method string) bool {
	switch method {
	case "forEach", "map", "flatMap", "filter", "reduce", "reduceRight", "sort", "toSorted":
		return true
	}
	return false
}

func isImmediateExit(statement *ast.Node, owner model.RepeatOwner) bool {
	if statement == nil {
		return false
	}
	if !ast.IsReturnStatement(statement) {
		return ast.IsThrowStatement(statement) || ast.IsBreakStatement(statement)
	}
	if !ast.IsFunctionExpression(owner) && !ast.IsArrowFunction(owner) {
		return true
	}
	parent := tsx.Parent(sharedmisc.OutermostExpression(owner))
	if !ast.IsCallExpression(parent) {
		return true
	}
	method, _ := coresyntaxast.StaticMemberName(tsx.Unreparse(parent.Expression()))
	return !continuingCallbacks(method)
}

func branchEndsCopyTraversal(statement *ast.Node, owner model.RepeatOwner) bool {
	if !collections.BranchEndsLoop(statement, owner) {
		return false
	}
	// A later callback invocation can append to the same captured accumulator.
	function := tsx.FindAncestor(owner, ast.IsFunctionLike)
	return function == nil || (!ast.IsArrowFunction(function) && !ast.IsFunctionExpression(function))
}

func exitsLoopImmediately(assignment *ast.Node, owner model.RepeatOwner) bool {
	statement := tsx.Parent(assignment)
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	block := tsx.Parent(statement)
	if !ast.IsBlock(block) {
		return false
	}
	statements := tsx.Statements(block)
	index := slices.Index(statements, statement)
	parent := tsx.Parent(block)
	if parent != owner && !ast.IsIfStatement(parent) {
		return false
	}
	// An assignment at the end of an if arm can also be followed by an exit.
	if index == len(statements)-1 && ast.IsIfStatement(parent) && ast.IsBlock(tsx.Parent(parent)) {
		statements = tsx.Statements(tsx.Parent(parent))
		index = slices.Index(statements, parent)
	}
	if index < 0 || index+1 >= len(statements) {
		return false
	}
	next := statements[index+1]
	if ast.IsIfStatement(next) {
		return next.AsIfStatement().ElseStatement != nil && branchEndsCopyTraversal(next, owner)
	}
	return isImmediateExit(next, owner)
}

// Taking the first item from each batch still copies the accumulator once per
// nonempty batch. Only switch owners when the outer loop has no other steps.
func firstItemConcatOwner(inner, assignment, result *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsForOfStatement(inner) || !ast.IsBlock(inner.Statement()) ||
		!ast.IsCallExpression(result) || len(tsx.Arguments(result)) != 1 {
		return nil
	}
	steps := tsx.Statements(inner.Statement())
	if len(steps) != 2 || steps[0] != assignment.Parent || !ast.IsBreakStatement(steps[1]) {
		return nil
	}
	body := inner
	if inner.Parent.Kind == ast.KindLabeledStatement {
		body = inner.Parent
	}
	if label := steps[1].AsBreakStatement().Label; label != nil &&
		(body == inner || body.AsLabeledStatement().Label.Text() != label.Text()) {
		return nil
	}
	outer := collections.FindRepeatOwner(inner, typeChecker)
	if outer == nil || !ast.IsForOfStatement(outer) || !ast.IsIdentifier(outer.Expression()) ||
		!onlyLoopStatement(outer.Statement(), body) {
		return nil
	}
	item, batch := collections.ElementBinding(inner), collections.ElementBinding(outer)
	if item == nil || batch == nil || !ast.IsIdentifier(item) || !ast.IsIdentifier(batch) ||
		!collections.SameIdentifier(tsx.Arguments(result)[0], item) || !collections.SameIdentifier(inner.Expression(), batch) ||
		!collections.NativeCollection(outer.Expression(), collections.Arrays, typeChecker) ||
		!collections.NativeCollection(inner.Expression(), collections.Arrays, typeChecker) {
		return nil
	}
	return outer
}

func isDotSplitLoop(owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsForOfStatement(owner) {
		return false
	}
	expression := callsyntax.SkipOuterExpressions(owner.Expression())
	if collections.IsDotSplitCall(expression) {
		return true
	}
	if ast.IsIdentifier(expression) {
		declaration := astkit.ValueDeclaration(expression, typeChecker)
		if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil &&
			tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 {
			return collections.IsDotSplitCall(callsyntax.SkipOuterExpressions(declaration.Initializer()))
		}
	}
	return false
}

func plainLoopItem(node *ast.Node) bool {
	value := callsyntax.SkipOuterExpressions(node)
	return ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindNullKeyword
}

func singleArraySeed(declaration, owner *ast.Node) (int, bool) {
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return 0, false
	}
	list := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(list) || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return 0, false
	}
	statement := tsx.Parent(list)
	// Sibling AST statement ranges meet at the end of the previous statement, including intervening trivia.
	if !ast.IsVariableStatement(statement) || tsx.Parent(statement) != tsx.Parent(owner) || statement.End() != owner.Pos() {
		return 0, false
	}
	seed := callsyntax.SkipOuterExpressions(declaration.Initializer())
	if !ast.IsArrayLiteralExpression(seed) || len(seed.Elements()) > collections.SmallLiteralLimit {
		return 0, false
	}
	for _, element := range seed.Elements() {
		if !plainLoopItem(element) {
			return 0, false
		}
	}
	return len(seed.Elements()), true
}

func onlyLoopStatement(body, statement *ast.Node) bool {
	if body == statement {
		return true
	}
	if !ast.IsBlock(body) {
		return false
	}
	statements := tsx.Statements(body)
	return len(statements) == 1 && statements[0] == statement
}

func fixedLoopCopy(assignment *ast.Node, owner model.RepeatOwner, result, declaration *ast.Node) bool {
	if !ast.IsForOfStatement(owner) || owner.AsForInOrOfStatement().AwaitModifier != nil ||
		!ast.IsExpressionStatement(tsx.Parent(assignment)) || !onlyLoopStatement(owner.Statement(), tsx.Parent(assignment)) ||
		!ast.IsArrayLiteralExpression(result) {
		return false
	}
	seedSize, known := singleArraySeed(declaration, owner)
	initializer := owner.AsForInOrOfStatement().Initializer
	if !known || !ast.IsVariableDeclarationList(initializer) {
		return false
	}
	items := callsyntax.SkipOuterExpressions(owner.Expression())
	declarations := initializer.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) == 0 {
		return false
	}
	item := declarations[0].Name()
	if item == nil || !ast.IsIdentifier(item) || !ast.IsArrayLiteralExpression(items) {
		return false
	}
	if seedSize+len(items.Elements())*(len(result.Elements())-1) > collections.SmallLiteralLimit {
		return false
	}
	for _, element := range items.Elements() {
		if !plainLoopItem(element) {
			return false
		}
	}
	var spread *ast.Node
	for _, element := range result.Elements() {
		if ast.IsSpreadElement(element) {
			if spread != nil {
				return false
			}
			spread = element
		}
	}
	if spread == nil {
		return false
	}
	for _, element := range result.Elements() {
		element = tsx.Unreparse(element)
		if element != spread && !collections.SameIdentifier(element, item) && !plainLoopItem(element) {
			return false
		}
	}
	return true
}

var parentLinkPattern = jsre.MustCompile("^parent(?:Id|Key)$", "i")

// Paths built from a leaf back to its root grow with tree depth. Appending
// instead of prepending would reverse the path.
func prependsAncestor(owner model.RepeatOwner, result *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsWhileStatement(owner) || !ast.IsBlock(owner.Statement()) || !ast.IsArrayLiteralExpression(result) {
		return false
	}
	elements := result.Elements()
	if len(elements) != 2 {
		return false
	}
	label, previous := tsx.Unreparse(elements[0]), elements[1]
	if !ast.IsPropertyAccessExpression(label) || !ast.IsSpreadElement(previous) {
		return false
	}
	item := tsx.Unreparse(label.Expression())
	if !ast.IsIdentifier(item) {
		return false
	}
	declaration := astkit.ValueDeclaration(item, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) ||
		tsx.Parent(tsx.Parent(tsx.Parent(declaration))) != owner.Statement() {
		return false
	}
	lookup := tsx.Unreparse(declaration.Initializer())
	if lookup == nil || !ast.IsCallExpression(lookup) {
		return false
	}
	callee := tsx.Unreparse(lookup.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "find" || !collections.IsStandardArrayCall(lookup, typeChecker) {
		return false
	}
	statements := tsx.Statements(owner.Statement())
	if len(statements) == 0 {
		return false
	}
	step := statements[len(statements)-1]
	if !ast.IsExpressionStatement(step) || !ast.IsBinaryExpression(tsx.Unreparse(step.Expression())) {
		return false
	}
	binary := tsx.Unreparse(step.Expression()).AsBinaryExpression()
	left, right := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)
	if binary.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsIdentifier(left) || !ast.IsPropertyAccessExpression(right) ||
		!parentLinkPattern.Test(right.Name().Text()) || !collections.SameIdentifier(tsx.Unreparse(right.Expression()), item) {
		return false
	}
	arguments := tsx.Arguments(lookup)
	if len(arguments) == 0 {
		return false
	}
	predicate := tsx.Unreparse(arguments[0])
	if !ast.IsArrowFunction(predicate) || !ast.IsBinaryExpression(tsx.Unreparse(predicate.Body())) {
		return false
	}
	test := tsx.Unreparse(predicate.Body()).AsBinaryExpression()
	probe := tsx.Unreparse(test.Right)
	return test.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken && ast.IsIdentifier(probe) &&
		astkit.ValueDeclaration(probe, typeChecker) == astkit.ValueDeclaration(left, typeChecker)
}

// A loop that awaits one fetch per iteration is paced by the network round trip, which costs far more
// than copying the page results accumulated so far.
func awaitsFetchEachIteration(owner model.RepeatOwner, context *rule.Context) bool {
	if !ast.IsIterationStatement(owner, false) {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) || ast.IsClassLike(node) {
			return false
		}
		if ast.IsAwaitExpression(node) && (callsGlobalFetch(node.Expression(), context) ||
			awaitsAxiosResponse(node, owner.Statement(), context.Checker)) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(owner.Statement())
}

// A wrapped client can have any name. Require a direct request in the loop body
// and the response type from axios itself, not a similarly named local type.
func awaitsAxiosResponse(awaited, body *ast.Node, typeChecker *checker.Checker) bool {
	declaration := tsx.Parent(awaited)
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() != awaited ||
		!ast.IsCallExpression(callsyntax.SkipOuterExpressions(awaited.Expression())) {
		return false
	}
	annotation := tsx.DeclaredType(declaration)
	if annotation == nil || !ast.IsTypeReferenceNode(annotation) {
		return false
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) || tsx.Parent(statement) != body {
		return false
	}
	name, imported := collections.ImportedName(annotation.AsTypeReferenceNode().TypeName, typeChecker, []string{"axios"})
	return imported && name == "AxiosResponse"
}

func callsGlobalFetch(awaited *ast.Node, context *rule.Context) bool {
	call := callsyntax.SkipOuterExpressions(awaited)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "fetch" {
		return false
	}
	declaration := astkit.ValueDeclaration(callee, context.Checker)
	return declaration == nil || reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration))
}

const ancestorCopyMessage = "Each step copies the accumulated path. For deep trees, append to a fresh array and reverse it once after the walk if intermediate paths are unobserved."
const arrayCopyMessage = "Each iteration copies the whole accumulated array before adding items, which takes quadratic time. Append in place with `result.push(...items)` on one fresh array if earlier versions are unobserved."
const objectCopyMessage = "Each iteration copies the whole accumulated object before adding keys, which takes quadratic time. Assign in place with `result[key] = value` on one fresh object if earlier versions are unobserved."

func copyMessage(copiesArray, ancestorPath bool) string {
	if ancestorPath {
		return ancestorCopyMessage
	}
	if copiesArray {
		return arrayCopyMessage
	}
	return objectCopyMessage
}

type copyReasonInput struct {
	assignment   *ast.Node
	owner        model.RepeatOwner
	result       *ast.Node
	symbol       *ast.Symbol
	copiesArray  bool
	ancestorPath bool
}

func copyReason(input copyReasonInput, context *rule.Context) string {
	if requestnode.IsTestSource(context.FS(), ast.GetSourceFileOfNode(input.assignment).FileName()) {
		return testSourceReason
	}
	if input.ancestorPath {
		return "The loop follows parent links. The number of copies depends on the depth of one path."
	}
	if awaitsFetchEachIteration(input.owner, context) {
		return "Each iteration waits for a network request, so the copy is small next to the request that supplies the next items."
	}
	if input.copiesArray && fixedLoopCopy(input.assignment, input.owner, input.result, input.symbol.ValueDeclaration) {
		return "The loop starts with a short literal array and only copies a proven small number of elements."
	}
	// The accumulator as a whole, so every addition and how often it repeats count towards its size.
	if ormprisma.RepeatProvenance(input.assignment, context).Size == collectionanalysis.CollectionSizeBounded &&
		ormprisma.CollectionProvenance(tsx.Unreparse(input.assignment.AsBinaryExpression().Left), context).Size == collectionanalysis.CollectionSizeBounded {
		return collectionanalysis.BOUNDED_COLLECTION_REASON
	}
	return ""
}

func CheckCollectionAssignment(assignment *ast.Node, context *rule.Context) {
	const ruleID = "loop-copy-accumulator"
	binary := assignment.AsBinaryExpression()
	target := tsx.Unreparse(binary.Left)
	if binary.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsIdentifier(target) {
		return
	}
	result := callsyntax.SkipOuterExpressions(binary.Right)
	proofOnly := context.Scan.ProofOnly(ruleID)
	if proofOnly && (!ast.IsCallExpression(result) || len(tsx.Arguments(result)) != 1 || !ast.IsCallExpression(tsx.Arguments(result)[0])) {
		return
	}
	typeChecker := context.Checker
	copiesArray := growingArrayCopy(result, target)
	if !copiesArray && !ast.IsObjectLiteralExpression(result) && !ast.IsCallExpression(result) {
		return
	}
	owner := collections.FindRepeatOwner(assignment, typeChecker)
	if owner == nil {
		return
	}
	if exitsLoopImmediately(assignment, owner) {
		if !copiesArray || proofOnly {
			return
		}
		owner = firstItemConcatOwner(owner, assignment, result, typeChecker)
		if owner == nil {
			return
		}
	}
	if isDotSplitLoop(owner, typeChecker) {
		return
	}
	symbol := collections.ExternalBinding(target, owner, typeChecker)
	if symbol == nil {
		return
	}
	if copiesArray {
		if !collections.NativeCollection(target, collections.Arrays, typeChecker) {
			return
		}
		if ast.IsCallExpression(result) && !collections.IsStandardArrayCall(result, typeChecker) {
			return
		}
	} else if !growingObjectCopy(result, target, owner, typeChecker) {
		return
	}
	writes := collections.WrittenBindings(owner, typeChecker)
	if writes.Mutated.Has(symbol) || writes.Passed.Has(symbol) {
		return
	}
	if reassigned, _ := writes.Reassigned.Get(symbol); reassigned != target {
		return
	}
	ancestorPath := copiesArray && prependsAncestor(owner, result, typeChecker)
	reason := copyReason(copyReasonInput{assignment, owner, result, symbol, copiesArray, ancestorPath}, context)
	var details *rule.Object
	if reason == "" && copiesArray && mappedArrayConcat(target, result, owner, symbol, context) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.MappedArrayConcat)
	} else if proofOnly {
		return
	}
	context.Report(assignment, ruleID, copyMessage(copiesArray, ancestorPath), reason, details)
}
