package ormormloop

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxConstantDepth = 6

// `list.slice(0, 2)` keeps a handful of items whatever the list holds.
const maxSlicedItems = 5

// Output arguments are followed this many calls deep to find where they are appended to.
const maxForwardingDepth = 3

var appendingMethods = map[string]bool{"push": true, "unshift": true, "splice": true}
var objectReaders = map[string]bool{"keys": true, "values": true, "entries": true}
var arrayNarrowers = map[string]bool{"filter": true, "slice": true, "map": true}

// The loop library operations declare a set of the same name and content.
var serviceLoopCollectionsListOperators = map[string]bool{"in": true, "$in": true}

const literalFlags = checker.TypeFlagsStringLiteral | checker.TypeFlagsNumberLiteral | checker.TypeFlagsBooleanLiteral | checker.TypeFlagsEnumLiteral

var whereBeforeTail = jsre.MustCompile(`\bWHERE\s*$`, "i")
var optionalSemicolon = jsre.MustCompile(`^;?$`, "")

func isArrayValue(node *ast.Node, typeChecker *checker.Checker) bool {
	typ := typeChecker.GetTypeAtLocation(node)
	return typ != nil && collections.IsArrayType(typ, typeChecker)
}

func hasConstFlag(declaration *ast.Node) bool {
	return tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0
}

// `{ in: ids }`, Mongo's `{ _id: { $in: ids } }` or TypeORM's `{ where: { id: In(ids) } }` hands
// the callee a whole key set; a relation filter such as `{ where: { folder: { id: In(ids) } } }`
// nests one level deeper.
func carriesInList(argument *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := skipOuterExpressions(argument)
	if ast.IsIdentifier(value) {
		symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
		var declaration *ast.Node
		if symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil && hasConstFlag(declaration) {
			value = skipOuterExpressions(declaration.Initializer())
		}
	}
	if depth > 2 || !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if ast.IsSpreadAssignment(property) && carriesInList(property.Expression(), typeChecker, depth+1) {
			return true
		}
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		initializer := tsx.Unreparse(property.Initializer())
		if (!ast.IsComputedPropertyName(property.Name()) && serviceLoopCollectionsListOperators[property.Name().Text()] &&
			isArrayValue(initializer, typeChecker)) ||
			isTypeormInList(initializer, typeChecker) ||
			carriesInList(initializer, typeChecker, depth+1) {
			return true
		}
	}
	return false
}

func isTypeormInList(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := skipOuterExpressions(expression)
	if !ast.IsCallExpression(value) {
		return false
	}
	callee := tsx.Unreparse(value.Expression())
	if !ast.IsIdentifier(callee) || len(astkit.Arguments(value)) != 1 {
		return false
	}
	imported := relcore.TypeormImportOf(callee, typeChecker)
	return imported != nil && *imported == "In" && isArrayValue(astkit.Argument(value, 0), typeChecker)
}

// forwardsToAppender reports whether the call hands the named value to a project function that appends to it.
func forwardsToAppender(call *ast.Node, name string, typeChecker *checker.Checker, depth int) bool {
	index := -1
	for position, argument := range astkit.Arguments(call) {
		if ast.IsIdentifier(argument) && argument.Text() == name {
			index = position
			break
		}
	}
	var target *ast.Node
	if index >= 0 {
		target = SignatureDeclaration(call, typeChecker)
	}
	if !IsProjectFunction(target) {
		return false
	}
	parameters := tsx.Parameters(target)
	if index >= len(parameters) {
		return false
	}
	parameter := parameters[index]
	return ast.IsIdentifier(parameter.Name()) && appendsTo(target, parameter.Name().Text(), typeChecker, depth+1)
}

// A list the callee appends to, such as `warnings` or a lookup cache, is an output rather than a
// key batch.
func appendsTo(declaration model.FunctionWithBody, name string, typeChecker *checker.Checker, depth int) bool {
	if depth > maxForwardingDepth {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) && appendingMethods[callee.Name().Text()] {
				receiver := tsx.Unreparse(callee.Expression())
				if ast.IsIdentifier(receiver) && receiver.Text() == name {
					return true
				}
			}
			if forwardsToAppender(node, name, typeChecker, depth) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(declaration.Body())
}

func isDrizzleBatchFilter(argument *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(argument) {
		return false
	}
	symbol := perfanalysis.ResolvedSymbol(tsx.Unreparse(argument.Expression()), typeChecker)
	if symbol == nil || !declaredInDrizzle(symbol.Declarations) {
		return false
	}
	callArguments := astkit.Arguments(argument)
	if symbol.Name == "inArray" {
		return len(callArguments) == 2 && queryloopsquery.IsBatchCollection(callArguments[1], owner, typeChecker, 0)
	}
	if symbol.Name != "and" {
		return false
	}
	for _, term := range callArguments {
		if isDrizzleBatchFilter(term, owner, typeChecker) {
			return true
		}
	}
	return false
}

// declaredInDrizzle is `declarations.some((item) => packageOf(item) === 'drizzle-orm')`.
func declaredInDrizzle(declarations []*ast.Node) bool {
	for _, declaration := range declarations {
		if packageName, ok := perfanalysis.PackageOf(declaration); ok && packageName == "drizzle-orm" {
			return true
		}
	}
	return false
}

// judgeSqlExecute decides the search at a Drizzle execute call: filtered reports whether its raw SQL ends in a WHERE
// predicate that is the binding.
func judgeSqlExecute(fileSystem vfs.FS, call *ast.Node, binding *ast.Symbol, typeChecker *checker.Checker) (filtered bool, decided bool) {
	if method, ok := stepName(call); !ok || method != "execute" || len(astkit.Arguments(call)) != 1 {
		return false, false
	}
	query := astkit.Argument(call, 0)
	if !ast.IsTaggedTemplateExpression(query) || !ast.IsTemplateExpression(query.AsTaggedTemplateExpression().Template) {
		return false, true
	}
	tagged := query.AsTaggedTemplateExpression()
	tag := perfanalysis.ResolvedSymbol(tsx.Unreparse(tagged.Tag), typeChecker)
	execute := SignatureDeclaration(call, typeChecker)
	family := ""
	if execute != nil {
		family, _ = OperationFamilyWithFileSystem(fileSystem, "execute", execute)
	}
	if tag == nil || tag.Name != "sql" || execute == nil || family != "drizzle" || !declaredInDrizzle(tag.Declarations) {
		return false, false
	}
	template := tagged.Template.AsTemplateExpression()
	spans := template.TemplateSpans.Nodes
	if len(spans) == 0 {
		return false, true
	}
	predicate := spans[len(spans)-1].AsTemplateSpan()
	precedingSql := template.Head.Text()
	if len(spans) >= 2 {
		precedingSql = spans[len(spans)-2].AsTemplateSpan().Literal.Text()
	}
	return whereBeforeTail.Test(precedingSql) &&
		optionalSemicolon.Test(jskit.Trim(predicate.Literal.Text())) &&
		typeChecker.GetSymbolAtLocation(predicate.Expression) == binding, true
}

func usesSqlFilter(fileSystem vfs.FS, declaration model.FunctionWithBody, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(declaration)
	if len(parameters) == 0 {
		return false
	}
	parameter := parameters[0].Name()
	if !ast.IsIdentifier(parameter) {
		return false
	}
	binding := typeChecker.GetSymbolAtLocation(parameter)
	if binding == nil {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) {
			if filtered, decided := judgeSqlExecute(fileSystem, node, binding, typeChecker); decided {
				return filtered
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(declaration.Body())
}

// A callee that takes the item keys as a list is already a batch API called per group.
func PassesCollection(fileSystem vfs.FS, call *ast.Node, declaration model.FunctionWithBody, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	callArguments := astkit.Arguments(call)
	for index, argument := range callArguments {
		if carriesInList(argument, typeChecker, 0) {
			return true
		}
		if len(callArguments) == 1 && isDrizzleBatchFilter(argument, owner, typeChecker) && usesSqlFilter(fileSystem, declaration, typeChecker) {
			return true
		}
		if !isArrayValue(argument, typeChecker) {
			continue
		}
		parameters := tsx.Parameters(declaration)
		if index >= len(parameters) {
			return true
		}
		parameter := parameters[index]
		if parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) ||
			!appendsTo(declaration, parameter.Name().Text(), typeChecker, 0) {
			return true
		}
	}
	return false
}

// lengthBoundCollection returns nil where the TS returns undefined.
func lengthBoundCollection(loop *ast.Node) *ast.Node {
	condition := skipOuterExpressions(loop.AsForStatement().Condition)
	if condition == nil || !ast.IsBinaryExpression(condition) {
		return nil
	}
	binary := condition.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if (operator == ast.KindLessThanToken || operator == ast.KindLessThanEqualsToken) &&
		ast.IsPropertyAccessExpression(binary.Right) && binary.Right.Name().Text() == "length" {
		return binary.Right.Expression()
	}
	return nil
}

// IteratedCollection is the collection a per-item loop walks; nil for retry, polling and queue-draining loops.
func IteratedCollection(owner model.RepeatOwner) *ast.Node {
	if ast.IsForOfStatement(owner) || ast.IsForInStatement(owner) {
		return owner.AsForInOrOfStatement().Expression
	}
	if ast.IsForStatement(owner) {
		return lengthBoundCollection(owner)
	}
	if !ast.IsFunctionLike(owner) {
		return nil
	}
	call := tsx.Parent(sharedmisc.OutermostExpression(owner))
	if call != nil && ast.IsCallExpression(call) {
		callee := tsx.Unreparse(call.Expression())
		if ast.IsPropertyAccessExpression(callee) {
			return collections.CallbackCollection(call)
		}
	}
	return nil
}

// constantInitializer returns an Expression or an EnumDeclaration node, nil where the TS returns undefined.
func constantInitializer(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(expression)
	if !ast.IsIdentifier(value) {
		return nil
	}
	symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil && ast.IsEnumDeclaration(declaration) {
		return declaration
	}
	if declaration != nil && ast.IsVariableDeclaration(declaration) && hasConstFlag(declaration) && declaration.Initializer() != nil {
		return skipOuterExpressions(declaration.Initializer())
	}
	return nil
}

func isConstantTable(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	table := constantInitializer(expression, typeChecker)
	if table != nil && ast.IsEnumDeclaration(table) {
		return true
	}
	if table == nil || !ast.IsObjectLiteralExpression(table) || len(table.Properties()) == 0 {
		return false
	}
	for _, property := range table.Properties() {
		if !ast.IsPropertyAssignment(property) || !IsConstantCollection(tsx.Unreparse(property.Initializer()), typeChecker, depth+1) {
			return false
		}
	}
	return true
}

// Lists written into the source, such as fallback chains or enum values, have a size fixed by the
// code. expression may be nil (TS `Expression | undefined`); depth defaults to 0 in the TS.
func IsConstantCollection(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if expression == nil || depth > maxConstantDepth {
		return false
	}
	value := skipOuterExpressions(expression)
	follow := func(child *ast.Node) bool { return IsConstantCollection(child, typeChecker, depth+1) }
	if ast.IsArrayLiteralExpression(value) {
		elements := value.Elements()
		if len(elements) == 0 {
			return false
		}
		for _, element := range elements {
			if ast.IsSpreadElement(element) && !follow(element.Expression()) {
				return false
			}
		}
		return true
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return follow(conditional.WhenTrue) && follow(conditional.WhenFalse)
	}
	// `await Promise.all(pair.map(load))` has as many items as the pair.
	if ast.IsAwaitExpression(value) {
		return follow(value.Expression())
	}
	if ast.IsIdentifier(value) {
		// A work queue seeded from a literal, such as a tree walk, keeps growing while the loop runs.
		symbol := perfanalysis.ResolvedSymbol(value, typeChecker)
		var declaration *ast.Node
		if symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration != nil && ast.IsVariableDeclaration(declaration) && queryloopsquery.IsGrownLater(declaration, typeChecker) {
			return false
		}
		initializer := constantInitializer(value, typeChecker)
		return initializer != nil && !ast.IsEnumDeclaration(initializer) && follow(initializer)
	}
	if ast.IsElementAccessExpression(value) || ast.IsPropertyAccessExpression(value) {
		return isConstantTable(value.Expression(), typeChecker, depth)
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	callee := tsx.Unreparse(value.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return returnsConstantCollection(value, typeChecker, depth)
	}
	method := callee.Name().Text()
	receiver := skipOuterExpressions(callee.Expression())
	callArguments := astkit.Arguments(value)
	if ast.IsIdentifier(receiver) && receiver.Text() == "Object" && objectReaders[method] {
		return len(callArguments) == 1 && IsConstantObject(callArguments[0], typeChecker)
	}
	if ast.IsIdentifier(receiver) && receiver.Text() == "Promise" && method == "all" {
		return len(callArguments) == 1 && follow(callArguments[0])
	}
	if method == "slice" && collections.IsStandardArrayCall(value, typeChecker) && slicesFewItems(value, typeChecker) {
		return true
	}
	if arrayNarrowers[method] && collections.IsStandardArrayCall(value, typeChecker) {
		return follow(receiver)
	}
	return returnsConstantCollection(value, typeChecker, depth)
}

func slicesFewItems(call *ast.Node, typeChecker *checker.Checker) bool {
	start := skipOuterExpressions(astkit.Argument(call, 0))
	end := skipOuterExpressions(astkit.Argument(call, 1))
	if start == nil || end == nil || !ast.IsNumericLiteral(start) {
		return false
	}
	startNumber, parsed := jskit.ToNumber(start.Text())
	return parsed && startNumber == 0 && isFewItems(end, typeChecker)
}

// A literal, or a constant such as an imported `BATCH_SIZE = 4`, whose type is that number.
func isFewItems(end *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsNumericLiteral(end) {
		number, parsed := jskit.ToNumber(end.Text())
		return parsed && number <= maxSlicedItems
	}
	typ := typeChecker.GetTypeAtLocation(end)
	if typ == nil || typ.Flags()&checker.TypeFlagsNumberLiteral == 0 {
		return false
	}
	number, isNumber := typ.AsLiteralType().Value().(jsnum.Number)
	return isNumber && float64(number) <= maxSlicedItems
}

func IsConstantObject(expression *ast.Node, typeChecker *checker.Checker) bool {
	table := constantInitializer(expression, typeChecker)
	if table == nil {
		return false
	}
	if ast.IsEnumDeclaration(table) {
		return true
	}
	if !ast.IsObjectLiteralExpression(table) {
		return false
	}
	for _, property := range table.Properties() {
		if ast.IsSpreadAssignment(property) {
			return false
		}
	}
	return true
}

// A project helper such as `selectSources()` that only returns a filtered constant list.
func returnsConstantCollection(call *ast.Node, typeChecker *checker.Checker, depth int) bool {
	declaration := SignatureDeclaration(call, typeChecker)
	if !IsProjectFunction(declaration) || declaration.Body() == nil || !ast.IsBlock(declaration.Body()) {
		return false
	}
	var results []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			results = append(results, tsx.Unreparse(node.Expression()))
		}
		tsx.ForEachChild(node, visit)
	}
	visit(declaration.Body())
	if len(results) == 0 {
		return false
	}
	for _, result := range results {
		if !IsConstantCollection(result, typeChecker, depth+1) {
			return false
		}
	}
	return true
}

// Items drawn from a literal union (an enum or a list of known names) are a fixed, small domain.
func HasLiteralDomain(owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	binding := collections.ElementBinding(owner)
	if binding == nil || !ast.IsIdentifier(binding) {
		return false
	}
	typ := typeChecker.GetTypeAtLocation(binding)
	members := []*checker.Type{typ}
	if typ.IsUnion() && typ.Types() != nil {
		members = typ.Types()
	}
	for _, member := range members {
		if member.Flags()&literalFlags == 0 {
			return false
		}
	}
	return true
}
