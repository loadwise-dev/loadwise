// Where a collection at a finding site comes from, so size-dependent rules can tell a table, request
// payload or file listing (large) from a literal or a capped slice (bounded) and everything else
// (unknown). Tracing follows local consts, destructuring and awaits, one hop into a project helper's
// returns (in this file or an imported one) and into a parameter through its callers in the program.
package ormprisma

import (
	"math"
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	maxHelperHops    = 1
	maxParameterHops = 2
	maxTraceSteps    = 60
)

func unknownTrace(reason string) collectionanalysis.Traced {
	return collectionanalysis.Traced{CollectionProvenance: collectionanalysis.CollectionProvenance{Size: "unknown", Reason: reason}}
}

func traceCount(result collectionanalysis.Traced) float64 {
	if result.Count != nil {
		return *result.Count
	}
	return collectionanalysis.SMALL_COLLECTION_LIMIT
}

func memberName(callee *ast.Node) string {
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}

// Only spread-free array returns have a length independent of the caller
// and trace. Keep one recent declaration per program, never a mutable result.
type arrayReturnBound struct {
	helper *ast.Node
	steps  int
	length int
}

var recentArrayReturn = rule.NewKey[*arrayReturnBound]("ormprisma.recentArrayReturn")

func literalReturnLength(returned []*ast.Node) (int, bool) {
	longest := 0
	for _, expression := range returned {
		if !ast.IsArrayLiteralExpression(expression) || len(expression.Elements()) > collectionanalysis.SMALL_COLLECTION_LIMIT {
			return 0, false
		}
		for _, item := range expression.Elements() {
			if tsx.Unreparse(item).Kind == ast.KindSpreadElement {
				return 0, false
			}
		}
		longest = max(longest, len(expression.Elements()))
	}
	return longest, true
}

func (bound *arrayReturnBound) result(trace *collectionanalysis.Trace) *collectionanalysis.Traced {
	trace.Steps += bound.steps
	result := collectionanalysis.Bounded("helper returns array literal", float64(bound.length), 0)
	return &result
}

func helperReturns(call *ast.Node, trace *collectionanalysis.Trace) *collectionanalysis.Traced {
	if trace.HelperHops >= maxHelperHops {
		return nil
	}
	helper := collectionanalysis.CalledFunction(call, func(node *ast.Node) *ast.Symbol { return collectionanalysis.SymbolOf(node, trace) })
	if helper == nil || trace.Visiting[helper] {
		return nil
	}
	var bound *arrayReturnBound
	remaining := maxTraceSteps - trace.Steps
	if program := trace.Context.Program; remaining > 0 && program != nil && program.Checker == trace.Context.Checker {
		bound = recentArrayReturn.InProgram(program, func() *arrayReturnBound { return new(arrayReturnBound) })
		if bound.helper == helper && bound.steps <= remaining {
			return bound.result(trace)
		}
	}
	returned := collectionanalysis.ReturnedExpressions(helper)
	if len(returned) == 0 {
		return nil
	}
	if bound != nil && len(returned) <= remaining {
		if length, ok := literalReturnLength(returned); ok {
			*bound = arrayReturnBound{helper: helper, steps: len(returned), length: length}
			return bound.result(trace)
		}
	}
	trace.Visiting[helper] = true
	trace.HelperHops++
	parts := make([]collectionanalysis.Traced, len(returned))
	for i, expression := range returned {
		parts[i] = classify(expression, trace)
	}
	result := collectionanalysis.Combine(parts)
	trace.HelperHops--
	delete(trace.Visiting, helper)
	if result.Size != "unknown" {
		result.Reason = "helper returns " + result.Reason
	}
	return &result
}

func isObjectStatic(callee *ast.Node, trace *collectionanalysis.Trace) string {
	if !ast.IsPropertyAccessExpression(callee) {
		return ""
	}
	receiver := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(receiver) || (receiver.Text() != "Object" && receiver.Text() != "Array") {
		return ""
	}
	typeChecker := trace.Context.Checker
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration == nil || !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(symbol.ValueDeclaration)) {
		return ""
	}
	scope := ast.GetSourceFileOfNode(callee).AsNode()
	if collections.MayChangeBefore(symbol, scope, callee.Pos(), typeChecker) || collections.WrittenBindings(scope, typeChecker).Aliases.Has(receiver.Text()) {
		return ""
	}
	return receiver.Text() + "." + callee.Name().Text()
}

func classifySlice(call, receiver *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	owner, _ := collections.StandardInterface(call, trace.Context.Checker)
	if owner == "Array" || owner == "ReadonlyArray" || owner == "String" {
		limit := collections.SliceWindowBound(call, trace.Context.Checker)
		if limit <= collectionanalysis.SMALL_COLLECTION_LIMIT {
			return collectionanalysis.Bounded(".slice() with a small window", float64(limit), 0)
		}
		origin := classify(receiver, trace)
		if limit != math.MaxInt && origin.Size == collectionanalysis.CollectionSizeLarge {
			return unknownTrace(".slice() with a fixed window above the small collection limit")
		}
		return origin
	}
	origin := classify(receiver, trace)
	if origin.Size == collectionanalysis.CollectionSizeBounded {
		return collectionanalysis.UNKNOWN
	}
	return origin
}

func classifyStaticCall(call *ast.Node, staticName string, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	if staticName == "Array.of" {
		arguments := tsx.Arguments(call)
		if slices.ContainsFunc(arguments, ast.IsSpreadElement) {
			return collectionanalysis.UNKNOWN
		}
		if owner, _ := collections.StandardInterface(call, trace.Context.Checker); owner != "ArrayConstructor" {
			return collectionanalysis.UNKNOWN
		}
		return collectionanalysis.Bounded("Array.of with fixed arguments", float64(len(arguments)), 0)
	}
	first := astkit.Argument(call, 0)
	if first == nil {
		return collectionanalysis.UNKNOWN
	}
	switch staticName {
	case "Object.entries", "Object.keys", "Object.values":
		return classify(first, trace)
	case "Array.from":
		return classifyArrayFrom(call, first, trace)
	}
	return collectionanalysis.UNKNOWN
}

func classifyArrayFrom(call, input *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	source := ast.SkipOuterExpressions(input, ast.OEKAll)
	if ast.IsIdentifier(source) {
		if constant := collections.UnchangedConstantBefore(source, call, trace.Context.Checker); constant != nil {
			source = ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
		}
	}
	if !ast.IsObjectLiteralExpression(source) {
		origin := classify(input, trace)
		if origin.Size != collectionanalysis.CollectionSizeBounded || ast.IsArrayLiteralExpression(source) || ast.IsStringLiteralLike(source) {
			return origin
		}
		// The number of keys in an array-like object says nothing about its length.
		typ := trace.Context.Checker.GetTypeAtLocation(input)
		if trace.Context.Checker.IsArrayType(typ) || checker.IsTupleType(typ) || typ.Flags()&checker.TypeFlagsStringLike != 0 {
			return origin
		}
		return collectionanalysis.UNKNOWN
	}
	// Iterators take precedence over length. A spread, computed key or custom
	// prototype could supply one. For plain properties the last length wins.
	var length *ast.Node
	for _, property := range source.Properties() {
		if ast.IsSpreadAssignment(property) {
			return collectionanalysis.UNKNOWN
		}
		name, known := collectionanalysis.PropertyNameText(property.Name())
		if !known || name == "__proto__" {
			return collectionanalysis.UNKNOWN
		}
		if name == "length" {
			if !ast.IsPropertyAssignment(property) {
				return collectionanalysis.UNKNOWN
			}
			length = tsx.Unreparse(property.Initializer())
		}
	}
	if size, ok := collectionanalysis.SmallLiteralValue(length); ok && ast.IsNumericLiteral(ast.SkipOuterExpressions(length, ast.OEKAll)) {
		return collectionanalysis.Bounded("Array.from with a small literal length", math.Trunc(size), 0)
	}
	return collectionanalysis.UNKNOWN
}

func classifyJsonCall(call *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	if first := astkit.Argument(call, 0); first != nil {
		parsed := classify(first, trace)
		if parsed.Size == "large" {
			return collectionanalysis.Large("parsed "+parsed.Reason, parsed.Source)
		}
	}
	return collectionanalysis.UNKNOWN
}

func classifyMemberCall(call, receiver *ast.Node, name string, trace *collectionanalysis.Trace) *collectionanalysis.Traced {
	var result collectionanalysis.Traced
	switch name {
	case "slice":
		result = classifySlice(call, receiver, trace)
	case "json", "split":
		result = classify(receiver, trace)
		if !result.Response && result.Size == "large" {
			result = collectionanalysis.Large(result.Reason+" parsed", result.Source)
		}
	case "flat", "flatMap":
		// Each item can expand into any number of entries, so only a large receiver says anything.
		result = classify(receiver, trace)
		if result.Size != "large" {
			result = collectionanalysis.UNKNOWN
		}
	case "map", "filter", "sort", "toSorted", "reverse", "toReversed", "concat", "entries", "keys", "values":
		parts := []collectionanalysis.Traced{classify(receiver, trace)}
		if name == "concat" {
			for _, argument := range tsx.Arguments(call) {
				parts = append(parts, classify(tsx.Unreparse(argument), trace))
			}
		}
		result = collectionanalysis.Sum(parts)
	default:
		return nil
	}
	return &result
}

func classifyKnownSourceCall(call *ast.Node, name string, trace *collectionanalysis.Trace) *collectionanalysis.Traced {
	projectHelper := collectionanalysis.CalledFunction(call, func(node *ast.Node) *ast.Symbol { return collectionanalysis.SymbolOf(node, trace) })
	// A project helper that happens to be named like a file API says nothing about its result size.
	if projectHelper == nil {
		switch name {
		case "readdir", "readdirSync", "glob", "globSync", "globby", "fastGlob", "fg":
			result := collectionanalysis.Large("file or directory listing", "file")
			return &result
		case "readFile", "readFileSync":
			result := collectionanalysis.Large("file content", "file")
			return &result
		}
	}
	if requestsources.IsRequestBodyRead(call, trace.Context.Checker) {
		result := collectionanalysis.Large("request body", "request")
		return &result
	}
	if requestsources.IsHttpCall(call) {
		result := unknownTrace("HTTP response")
		result.Response = true
		return &result
	}
	return ormList(call, trace.Context.Context)
}

func classifyCall(call *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if staticName := isObjectStatic(callee, trace); staticName != "" {
		return classifyStaticCall(call, staticName, trace)
	}
	if ast.IsPropertyAccessExpression(callee) {
		receiver := tsx.Unreparse(callee.Expression())
		if ast.IsIdentifier(receiver) && receiver.Text() == "JSON" {
			return classifyJsonCall(call, trace)
		}
	}
	name := memberName(callee)
	if known := classifyKnownSourceCall(call, name, trace); known != nil {
		return *known
	}
	if ast.IsPropertyAccessExpression(callee) {
		if member := classifyMemberCall(call, tsx.Unreparse(callee.Expression()), name, trace); member != nil {
			return *member
		}
	}
	if result := helperReturns(call, trace); result != nil {
		return *result
	}
	return collectionanalysis.UNKNOWN
}

func classifyProperty(container collectionanalysis.Traced, property *string) collectionanalysis.Traced {
	if container.Response {
		if property != nil {
			switch *property {
			case "data", "items", "results", "records", "rows", "nodes", "edges", "entries", "list":
				return collectionanalysis.Large("list response ."+*property, "http-response")
			}
		}
		container.Reason = "HTTP response field"
		return container
	}
	if container.Size == "large" {
		key := "[key]"
		if property != nil {
			key = *property
		}
		container.Reason += "." + key
		return container
	}
	// A literal object has fixed keys, but the values under them can be any size.
	return collectionanalysis.UNKNOWN
}

// Every repeat around node within its function; bounded when nothing repeats it. Nested repeats multiply.
func classifyRepeats(node, boundary *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	iterables, ok := collectionanalysis.EnclosingIterables(node, boundary)
	if !ok {
		return unknownTrace("repeated by a while loop or callback")
	}
	if len(iterables) == 0 {
		return collectionanalysis.Bounded("fixed number of additions", 1, 0)
	}
	return classifyIterables(iterables, trace)
}

func classifyIterables(iterables []collectionanalysis.RepeatDomain, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	parts := make([]collectionanalysis.Traced, len(iterables))
	for i, iterable := range iterables {
		parts[i] = classifyIterable(iterable, trace)
	}
	return collectionanalysis.Product(parts)
}

func classifyIterable(iterable collectionanalysis.RepeatDomain, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	if iterable.IsTripCount() {
		return collectionanalysis.Bounded("counting loop over small literals", iterable.TripCount, 0)
	}
	return classify(iterable.Expression, trace)
}

// The entries one run of mutation adds: each plain argument of push(a, b) adds one entry, a spread adds
// its whole collection, and list = [...list, row] adds what the new value holds beyond the old one.
func classifyAddedEntries(mutation, reference *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	if ast.IsCallExpression(mutation) {
		callee := tsx.Unreparse(mutation.Expression())
		items := tsx.Arguments(mutation)
		// splice(start, deleteCount, ...items) only adds its items.
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "splice" {
			items = items[min(2, len(items)):]
		}
		return classifySpreadEntries(items, ast.KindSpreadElement, "pushed entries", trace)
	}
	if !ast.IsBinaryExpression(mutation) || tsx.Unreparse(mutation.AsBinaryExpression().Left) != reference {
		return collectionanalysis.Bounded("one assigned entry", 1, 0)
	}
	return classify(tsx.Unreparse(mutation.AsBinaryExpression().Right), trace)
}

// One mutation repeated repeats times. acc = [...acc, ...acc, row] copies the accumulator twice per run,
// so its contents multiply by 2 on every repeat; that factor is kept apart and applied to the whole total.
func repeatedAddition(repeats, added collectionanalysis.Traced) collectionanalysis.Traced {
	copies := added.SelfReferences
	total := collectionanalysis.Product([]collectionanalysis.Traced{repeats, added})
	if copies < 2 || total.Size != "bounded" {
		return total
	}
	growthFactor := math.Pow(copies, traceCount(repeats))
	if growthFactor > collectionanalysis.SMALL_COLLECTION_LIMIT {
		return unknownTrace("accumulator copies itself repeatedly")
	}
	total.GrowthFactor = &growthFactor
	return total
}

// The initial value plus every addition, multiplied by any self-copying growth.
func withAdditions(initial collectionanalysis.Traced, additions []collectionanalysis.Traced) collectionanalysis.Traced {
	if len(additions) == 0 {
		return initial
	}
	total := collectionanalysis.Sum(append([]collectionanalysis.Traced{initial}, additions...))
	growthFactor := 1.0
	for _, addition := range additions {
		if addition.GrowthFactor != nil {
			growthFactor *= *addition.GrowthFactor
		}
	}
	if total.Size == "bounded" && growthFactor > 1 {
		return collectionanalysis.Bounded(total.Reason, traceCount(total)*growthFactor, 0)
	}
	return total
}

// A fallback or conditional can return the original array. Check how that
// result is used, so an alias can escape but a length read or slice cannot.
func collectionReferenceValue(reference *ast.Node) *ast.Node {
	for {
		value := sharedmisc.OutermostExpression(reference)
		parent := tsx.Parent(value)
		if ast.IsConditionalExpression(parent) && tsx.Unreparse(parent.AsConditionalExpression().Condition) != value {
			reference = parent
			continue
		}
		if !ast.IsBinaryExpression(parent) {
			return value
		}
		binary := parent.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		if operator != ast.KindQuestionQuestionToken && operator != ast.KindBarBarToken &&
			!(operator == ast.KindAmpersandAmpersandToken && tsx.Unreparse(binary.Right) == value) {
			return value
		}
		reference = parent
	}
}

// Choosing a collection for a for-of loop does not give any other code
// the collection itself. Any additional use of the alias can expose it.
func iterationOnlyAlias(value, scope *ast.Node, trace *collectionanalysis.Trace) bool {
	declaration := tsx.Parent(value)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 || ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return false
	}
	uses := coresyntaxast.ReferencesOf(declaration.Name(), scope, trace.Context.Checker)
	if len(uses) != 1 {
		return false
	}
	loop := tsx.Parent(uses[0])
	return ast.IsForOfStatement(loop) && tsx.Unreparse(loop.AsForInOrOfStatement().Expression) == uses[0]
}

// A single index or length write can create arbitrarily many holes. For-of
// visits those holes whether it reads the array directly or through an alias.
func canResizeByAssignment(value *ast.Node) bool {
	member := tsx.Parent(value)
	if !ast.IsElementAccessExpression(member) && !(ast.IsPropertyAccessExpression(member) && member.Name().Text() == "length") {
		return false
	}
	return tsx.Unreparse(member.Expression()) == value && ast.IsAssignmentTarget(sharedmisc.OutermostExpression(member))
}

// An index below the original upper bound cannot increase that bound, even
// after truncation. Keep the original bound across a reset on only one path.
func preservesArrayBound(member *ast.Node, bound float64) bool {
	name, known := coresyntaxast.StaticMemberName(member)
	if !known || name == "__proto__" {
		return false
	}
	if name != "length" {
		// Only canonical unsigned decimal property names below 2^32-1 are indices.
		index, err := strconv.ParseUint(name, 10, 32)
		return err != nil || index == math.MaxUint32 || strconv.FormatUint(index, 10) != name || float64(index) < bound
	}
	target := sharedmisc.OutermostExpression(member)
	assignment := tsx.Parent(target)
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
		tsx.Unreparse(assignment.AsBinaryExpression().Left) != target {
		return false
	}
	value, known := collectionanalysis.SmallLiteralValue(assignment.AsBinaryExpression().Right)
	return known && value == 0
}

// Values added after the declaration: pushes and assignments contribute what they add times how often.
func classifyAdditions(declaration *ast.Node, trace *collectionanalysis.Trace, bound *float64) []collectionanalysis.Traced {
	var scope *ast.Node
	if ast.IsParameterDeclaration(declaration) {
		scope = tsx.Parent(declaration)
	} else {
		scope = tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	}
	if scope == nil {
		return nil
	}
	var additions []collectionanalysis.Traced
	references := collectionanalysis.ReferencesIn(scope, declaration, trace)
	iterationAlias := false
	var resizedBinding *ast.Node
	typeChecker := trace.Context.Checker
	isArray := func(identifier *ast.Node) bool {
		// A widened binding can hide the array type of the initial value.
		if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil &&
			ast.IsArrayLiteralExpression(sharedmisc.UnwrapExpression(declaration.Initializer())) {
			return true
		}
		return typeChecker.IsArrayType(typeChecker.GetTypeAtLocation(identifier))
	}
	for _, identifier := range references {
		reference := collectionReferenceValue(identifier)
		if resizedBinding == nil && canResizeByAssignment(reference) {
			if bound != nil && preservesArrayBound(tsx.Parent(reference), *bound) && isArray(identifier) {
				continue
			}
			resizedBinding = identifier
		}
		if collectionanalysis.Escapes(reference, trace) {
			if reference != identifier && iterationOnlyAlias(reference, scope, trace) {
				iterationAlias = true
				continue
			}
			additions = append(additions, unknownTrace("passed to other code that may fill it"))
			continue
		}
		mutation := collectionanalysis.IsMutationOf(reference)
		if mutation == nil {
			continue
		}
		repeats := classifyRepeats(mutation, scope, trace)
		additions = append(additions, repeatedAddition(repeats, classifyAddedEntries(mutation, reference, trace)))
	}
	if resizedBinding != nil && (iterationAlias || isArray(resizedBinding)) {
		additions = append(additions, unknownTrace("an indexed or length assignment may extend the iterated array"))
	}
	return additions
}

func classifyVariable(declaration *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	statement := tsx.Parent(tsx.Parent(declaration))
	if ast.IsForOfStatement(statement) || ast.IsForInStatement(statement) {
		return unknownTrace("loop element")
	}
	// declare const rows: Row[] is filled outside the source, not declared empty.
	initializer := tsx.Unreparse(declaration.Initializer())
	if initializer == nil && collectionanalysis.IsAmbient(declaration) {
		return unknownTrace("ambient declaration")
	}
	var initial collectionanalysis.Traced
	if initializer != nil {
		initial = classify(initializer, trace)
	} else {
		initial = collectionanalysis.Bounded("declared empty", 0, 0)
	}
	return withAdditions(initial, classifyAdditions(declaration, trace, initial.Count))
}

// PromiseAllBinding maps one destructured result to its input. A rest binding
// collects several results, and a preceding spread makes the index uncertain.
func PromiseAllBinding(element *ast.Node, context *rule.Context) *ast.Node {
	pattern := tsx.Parent(element)
	holder := tsx.Parent(pattern)
	if !ast.IsArrayBindingPattern(pattern) || element.AsBindingElement().DotDotDotToken != nil ||
		!ast.IsVariableDeclaration(holder) || holder.Initializer() == nil {
		return nil
	}
	call := collectionanalysis.StripExpression(holder.Initializer())
	if !ast.IsCallExpression(call) {
		return nil
	}
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "all" {
		return nil
	}
	first := astkit.Argument(call, 0)
	if first == nil {
		return nil
	}
	list := ast.SkipOuterExpressions(first, ast.OEKAll)
	source := fixedArrayElement(list, float64(slices.Index(pattern.Elements(), element)))
	if source == nil {
		return nil
	}
	if owner, _ := collections.StandardInterface(call, context.Checker); owner != "PromiseConstructor" {
		return nil
	}
	return source
}

func collectionPropertyName(node *ast.Node) *string {
	name, ok := collectionanalysis.PropertyNameText(node)
	if !ok {
		return nil
	}
	return &name
}

func classifyBinding(element *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	pattern := tsx.Parent(element)
	holder := tsx.Parent(pattern)
	var property *string
	if ast.IsObjectBindingPattern(pattern) {
		key := element.AsBindingElement().PropertyName
		if key == nil {
			key = element.Name()
		}
		property = collectionPropertyName(key)
	} else {
		if item := PromiseAllBinding(element, trace.Context.Context); item != nil {
			return classify(item, trace)
		}
		index := slices.Index(pattern.Elements(), element)
		text := jskit.NumberToString(float64(index))
		property = &text
	}
	var source collectionanalysis.Traced
	switch {
	case ast.IsBindingElement(holder):
		source = classifyBinding(holder, trace)
	case ast.IsVariableDeclaration(holder) && holder.Initializer() != nil:
		source = classify(tsx.Unreparse(holder.Initializer()), trace)
	case ast.IsParameterDeclaration(holder):
		// The callers' arguments are already read at property.
		return classifyParameter(holder, trace, property)
	default:
		return collectionanalysis.UNKNOWN
	}
	return classifyProperty(source, property)
}

func hasRequestDecorator(parameter *ast.Node) bool {
	if !ast.CanHaveDecorators(parameter) {
		return false
	}
	for _, decorator := range parameter.Decorators() {
		expression := tsx.Unreparse(decorator.Expression())
		if !ast.IsCallExpression(expression) {
			continue
		}
		callee := tsx.Unreparse(expression.Expression())
		if !ast.IsIdentifier(callee) {
			continue
		}
		switch callee.Text() {
		case "Body", "Query", "Param", "Params", "UploadedFiles":
			return true
		}
	}
	return false
}

func argumentProperty(argument *ast.Node, property string, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(value) {
		return classifyProperty(classify(argument, trace), &property)
	}
	for _, member := range value.Properties() {
		if ast.IsPropertyAssignment(member) {
			if name, ok := collectionanalysis.PropertyNameText(member.Name()); ok && name == property {
				return classify(tsx.Unreparse(member.Initializer()), trace)
			}
		}
		if ast.IsShorthandPropertyAssignment(member) && member.Name().Text() == property {
			return classify(member.Name(), trace)
		}
	}
	return collectionanalysis.UNKNOWN
}

var commonJSExports = jsre.MustCompile(`\b(?:module\.)?exports\b`, "")

// Exported functions, CommonJS modules and methods (reachable through an interface or an injected
// instance) can have callers the program does not show, so their callers prove only a large size.
func callableOnlyInProgram(fn *ast.Node) bool {
	declaration := fn
	if !ast.IsFunctionDeclaration(fn) {
		declaration = tsx.Parent(fn)
	}
	if !ast.IsFunctionDeclaration(declaration) && !(ast.IsVariableDeclaration(declaration) && ast.IsIdentifier(declaration.Name())) {
		return false
	}
	if ast.GetCombinedModifierFlags(declaration)&(ast.ModifierFlagsExport|ast.ModifierFlagsDefault) != 0 {
		return false
	}
	identifier := declaration.Name()
	source := ast.GetSourceFileOfNode(fn)
	if identifier == nil || !ast.IsIdentifier(identifier) || identifier.Text() == "" || commonJSExports.Test(source.Text()) {
		return false
	}
	name := identifier.Text()
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(statement) {
			expression := tsx.Unreparse(statement.Expression())
			if ast.IsIdentifier(expression) && expression.Text() == name {
				return false
			}
		}
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		clause := statement.AsExportDeclaration().ExportClause
		if clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		for _, element := range clause.Elements() {
			exported := element.AsExportSpecifier().PropertyName
			if exported == nil {
				exported = element.Name()
			}
			if exported.Text() == name {
				return false
			}
		}
	}
	return true
}

// knownParameterInputs describes the arguments seen in this program. Exported
// functions can also receive other inputs, so it cannot prove a public bound.
func knownParameterInputs(parameter *ast.Node, trace *collectionanalysis.Trace, property *string) collectionanalysis.Traced {
	if hasRequestDecorator(parameter) {
		return collectionanalysis.Large("request payload parameter", "request")
	}
	fn := tsx.Parent(parameter)
	if !collectionanalysis.IsFunctionWithBody(fn) || trace.ParameterHops >= maxParameterHops {
		return unknownTrace("parameter")
	}
	callback := tsx.Parent(fn)
	if ast.IsCallExpression(callback) && slices.ContainsFunc(tsx.Arguments(callback), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == fn }) {
		return unknownTrace("callback parameter")
	}
	index := slices.Index(tsx.Parameters(fn), parameter)
	var callers []*ast.Node
	if parameter.AsParameterDeclaration().DotDotDotToken == nil {
		callers, _ = collectionanalysis.CallersOf(fn, trace.Context.Program.TS, func(node *ast.Node) *ast.Symbol { return collectionanalysis.SymbolOf(node, trace) })
	}
	if len(callers) == 0 {
		return unknownTrace("parameter without traceable callers")
	}
	trace.ParameterHops++
	passed := make([]collectionanalysis.Traced, len(callers))
	for i, call := range callers {
		argument := astkit.Argument(call, index)
		switch {
		case argument == nil:
			passed[i] = collectionanalysis.UNKNOWN
		case property == nil:
			passed[i] = classify(argument, trace)
		default:
			passed[i] = argumentProperty(argument, *property, trace)
		}
	}
	trace.ParameterHops--

	// One caller passing a large collection is enough to make the work grow; bounded needs every caller.
	largest := collectionanalysis.Combine(passed)
	if largest.Size == "large" {
		return collectionanalysis.Large("a caller passes "+largest.Reason, largest.Source)
	}
	if largest.Size != "bounded" {
		return unknownTrace("callers disagree")
	}
	return collectionanalysis.Bounded("every caller passes a bounded collection", traceCount(largest), 0)
}

func classifyParameter(parameter *ast.Node, trace *collectionanalysis.Trace, property *string) collectionanalysis.Traced {
	passedBound := knownParameterInputs(parameter, trace, property)
	if passedBound.Size != collectionanalysis.CollectionSizeBounded {
		return passedBound
	}
	if !callableOnlyInProgram(tsx.Parent(parameter)) {
		return unknownTrace("callers outside the program")
	}
	// The function can fill or replace the parameter before using it: ids.push(...payload) or ids = payload.
	var additions []collectionanalysis.Traced
	if property == nil {
		additions = classifyAdditions(parameter, trace, passedBound.Count)
	}
	filled := withAdditions(passedBound, additions)
	if filled.Size == "large" {
		return collectionanalysis.Large("the function fills it with "+filled.Reason, filled.Source)
	}
	return filled
}

func classifyIdentifier(identifier *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	symbol := collectionanalysis.SymbolOf(identifier, trace)
	if symbol == nil {
		return collectionanalysis.UNKNOWN
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration == nil {
		return collectionanalysis.UNKNOWN
	}
	// A collection built from itself, such as all = [...all, item], grows through its other parts.
	if trace.Visiting[declaration] {
		return collectionanalysis.Bounded("self reference", 0, 1)
	}
	if ast.IsEnumDeclaration(declaration) {
		return collectionanalysis.Bounded("enum", float64(len(declaration.Members())), 0)
	}
	trace.Visiting[declaration] = true
	result := collectionanalysis.UNKNOWN
	switch declaration.Kind {
	case ast.KindVariableDeclaration:
		if ast.IsIdentifier(declaration.Name()) {
			result = classifyVariable(declaration, trace)
		}
	case ast.KindBindingElement:
		result = classifyBinding(declaration, trace)
	case ast.KindParameter:
		result = classifyParameter(declaration, trace, nil)
	}
	delete(trace.Visiting, declaration)
	return result
}

// Element index of an array literal, written inline or held by an unchanged local const.
func literalElement(container *ast.Node, index float64, trace *collectionanalysis.Trace) *ast.Node {
	list := collectionanalysis.StripExpression(container)
	if ast.IsIdentifier(list) {
		symbol := collectionanalysis.SymbolOf(list, trace)
		if symbol == nil {
			return nil
		}
		declaration := symbol.ValueDeclaration
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
			return nil
		}
		if tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 || len(classifyAdditions(declaration, trace, nil)) > 0 {
			return nil
		}
		list = collectionanalysis.StripExpression(tsx.Unreparse(declaration.Initializer()))
	}
	return fixedArrayElement(list, index)
}

func fixedArrayElement(list *ast.Node, index float64) *ast.Node {
	if !ast.IsArrayLiteralExpression(list) || index < 0 || index >= float64(len(list.Elements())) || index != math.Trunc(index) {
		return nil
	}
	for _, element := range list.Elements()[:int(index)+1] {
		if ast.IsSpreadElement(tsx.Unreparse(element)) {
			return nil
		}
	}
	return tsx.Unreparse(list.Elements()[int(index)])
}

func classifyElementAccess(node *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	key := ast.SkipOuterExpressions(tsx.Unreparse(node.AsElementAccessExpression().ArgumentExpression), ast.OEKAll)
	receiver := tsx.Unreparse(node.Expression())
	// A literal bounds how many elements it has, not how large each element is.
	if ast.IsNumericLiteral(key) {
		index, _ := jskit.ToNumber(key.Text())
		if element := literalElement(receiver, index, trace); element != nil {
			return classify(element, trace)
		}
		return collectionanalysis.UNKNOWN
	}
	return classifyProperty(classify(receiver, trace), collectionPropertyName(key))
}

func classifyBinary(node *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	binary := node.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindQuestionQuestionToken, ast.KindBarBarToken:
		return collectionanalysis.Combine([]collectionanalysis.Traced{classify(tsx.Unreparse(binary.Left), trace), classify(tsx.Unreparse(binary.Right), trace)})
	case ast.KindAmpersandAmpersandToken:
		return classify(tsx.Unreparse(binary.Right), trace)
	}
	return collectionanalysis.UNKNOWN
}

func classifySpreadEntries(entries []*ast.Node, kind ast.Kind, reason string, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	var spreads []collectionanalysis.Traced
	for _, entry := range entries {
		entry = tsx.Unreparse(entry)
		if entry.Kind == kind {
			spreads = append(spreads, classify(tsx.Unreparse(entry.Expression()), trace))
		}
	}
	fixed := collectionanalysis.Bounded(reason, float64(len(entries)-len(spreads)), 0)
	return collectionanalysis.Sum(append([]collectionanalysis.Traced{fixed}, spreads...))
}

func classifyLiteralContainer(node *ast.Node, trace *collectionanalysis.Trace) *collectionanalysis.Traced {
	if ast.IsArrayLiteralExpression(node) {
		if len(node.Elements()) > collectionanalysis.SMALL_COLLECTION_LIMIT {
			return &collectionanalysis.UNKNOWN
		}
		result := classifySpreadEntries(node.Elements(), ast.KindSpreadElement, "array literal", trace)
		return &result
	}
	if ast.IsObjectLiteralExpression(node) {
		result := classifySpreadEntries(node.Properties(), ast.KindSpreadAssignment, "object literal", trace)
		return &result
	}
	return nil
}

func classify(expression *ast.Node, trace *collectionanalysis.Trace) collectionanalysis.Traced {
	trace.Steps++
	if trace.Steps > maxTraceSteps {
		return collectionanalysis.UNKNOWN
	}
	node := collectionanalysis.StripExpression(expression)
	if container := classifyLiteralContainer(node, trace); container != nil {
		return *container
	}
	if ast.IsStringLiteralLike(node) {
		return collectionanalysis.Bounded("literal", float64(jskit.Length(node.Text())), 0)
	}
	switch node.Kind {
	case ast.KindNumericLiteral:
		return collectionanalysis.Bounded("literal", 1, 0)
	case ast.KindIdentifier:
		return classifyIdentifier(node, trace)
	case ast.KindPropertyAccessExpression:
		// Upload middleware such as multer's array(field, maxCount), fields([{ maxCount }]) or limits.files caps
		// req.files where Loadwise does not follow it, so uploaded files are not proven unbounded.
		name := node.Name().Text()

		if requestsources.IsRequestPayload(node, trace.Context.Checker) {
			if name == "files" {
				return collectionanalysis.UNKNOWN
			}
			return collectionanalysis.Large("request "+name, "request")
		}
		return classifyProperty(classify(tsx.Unreparse(node.Expression()), trace), &name)
	case ast.KindElementAccessExpression:
		return classifyElementAccess(node, trace)
	case ast.KindCallExpression:
		return classifyCall(node, trace)
	case ast.KindConditionalExpression:
		conditional := node.AsConditionalExpression()
		return collectionanalysis.Combine([]collectionanalysis.Traced{classify(tsx.Unreparse(conditional.WhenTrue), trace), classify(tsx.Unreparse(conditional.WhenFalse), trace)})
	case ast.KindBinaryExpression:
		return classifyBinary(node, trace)
	}
	return collectionanalysis.UNKNOWN
}

func newTrace(context *rule.Context) *collectionanalysis.Trace {
	return &collectionanalysis.Trace{Context: &model.PerformanceRuleContext{Context: context}, Visiting: make(map[*ast.Node]bool)}
}

func finish(result collectionanalysis.Traced) collectionanalysis.CollectionProvenance {
	// Response data only counts once a list property such as .data or .items is read.
	if result.Response && result.Size != "large" {
		return collectionanalysis.CollectionProvenance{Size: "unknown", Reason: "HTTP response without a list property"}
	}
	return result.CollectionProvenance
}

// CollectionProvenance identifies where the collection an expression evaluates to comes from: large, bounded or unknown.
func CollectionProvenance(expression *ast.Node, context *rule.Context) collectionanalysis.CollectionProvenance {
	return finish(classify(expression, newTrace(context)))
}

// RepeatProvenance is the size of what repeats node inside its function: the loops and iteration
// callbacks around it. Bounded when nothing repeats it; unknown under a while loop.
func RepeatProvenance(node *ast.Node, context *rule.Context) collectionanalysis.CollectionProvenance {
	owner := tsx.FindAncestor(node, func(ancestor *ast.Node) bool { return ast.IsFunctionLike(ancestor) || ast.IsSourceFile(ancestor) })
	return finish(classifyRepeats(node, owner, newTrace(context)))
}

// LoopDomainProvenance finds the collections the loops and iteration callbacks around node walk, up to the
// function that is not itself an iteration callback. Unknown when no walked collection is found, so a repeat
// the trace cannot see never reads as bounded.
func LoopDomainProvenance(node *ast.Node, context *rule.Context) collectionanalysis.CollectionProvenance {
	return finish(loopDomainTrace(node, context))
}

func loopDomainTrace(node *ast.Node, context *rule.Context) collectionanalysis.Traced {
	boundary := tsx.FindAncestor(tsx.Parent(node), func(ancestor *ast.Node) bool {
		return ast.IsSourceFile(ancestor) || (ast.IsFunctionLike(ancestor) && !collectionanalysis.IsIterationCallback(ancestor))
	})
	iterables, ok := collectionanalysis.EnclosingIterables(node, boundary)
	if !ok || len(iterables) == 0 {
		return unknownTrace("loop domain not traced")
	}
	return classifyIterables(iterables, newTrace(context))
}
