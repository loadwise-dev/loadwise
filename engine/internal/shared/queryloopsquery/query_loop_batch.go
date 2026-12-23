package queryloopsquery

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var elementMutators = map[string]bool{"push": true, "unshift": true, "splice": true, "fill": true, "copyWithin": true}

const maximumCompoundSelectorDepth = 4

// Whether `body` grows or rewrites the array bound to `name` (chunk.push(x), chunk[0] = x).
func mutatesElement(body *ast.Node, name string) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(expressionOf(node)) {
			callee := expressionOf(node)
			receiver := skipOuterExpressions(expressionOf(callee))
			if ast.IsIdentifier(receiver) && receiver.Text() == name && elementMutators[callee.Name().Text()] {
				return true
			}
		}
		if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			target := skipOuterExpressions(tsx.Unreparse(node.AsBinaryExpression().Left))
			if ast.IsElementAccessExpression(target) {
				receiver := skipOuterExpressions(expressionOf(target))
				if ast.IsIdentifier(receiver) && receiver.Text() == name {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(body)
}

// A collection of singleton arrays stops being one when a later step pushes into its elements.
func elementsMayChange(declaration *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node != declaration.Name() && typeChecker.GetSymbolAtLocation(node) == symbol {
			if useMayChangeElements(node) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(sourceFileOf(declaration).AsNode())
}

// useMayChangeElements reports whether this use of a collection reaches into its elements: an index read, or a loop
// or callback that mutates them.
func useMayChangeElements(node *ast.Node) bool {
	parent := parentOf(node)
	if ast.IsElementAccessExpression(parent) && expressionOf(parent) == node {
		return true
	}
	if ast.IsForOfStatement(parent) && tsx.Unreparse(parent.AsForInOrOfStatement().Expression) == node {
		return loopMutatesElement(parent.AsForInOrOfStatement())
	}
	if ast.IsPropertyAccessExpression(parent) && expressionOf(parent) == node && ast.IsCallExpression(parentOf(parent)) {
		return callbackMutatesElement(parentOf(parent))
	}
	return false
}

func loopMutatesElement(loop *ast.ForInOrOfStatement) bool {
	var variable *ast.Node
	if ast.IsVariableDeclarationList(loop.Initializer) {
		variable = loop.Initializer.AsVariableDeclarationList().Declarations.Nodes[0].Name()
	}
	return variable != nil && ast.IsIdentifier(variable) && mutatesElement(loop.Statement, variable.Text())
}

// callbackMutatesElement reports whether the call's callback mutates its first parameter.
func callbackMutatesElement(call *ast.Node) bool {
	callback := astkit.Argument(call, 0)
	if callback != nil {
		callback = skipOuterExpressions(callback)
	}
	var parameter *ast.Node
	if callback != nil && ast.IsFunctionLike(callback) {
		if parameters := tsx.Parameters(callback); len(parameters) > 0 {
			parameter = parameters[0].Name()
		}
	}
	return callback != nil && parameter != nil && ast.IsIdentifier(parameter) && mutatesElement(callback, parameter.Text())
}

func projectsSingletons(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	if depth > 6 {
		return false
	}
	value := skipOuterExpressions(expression)
	singleton := func(item *ast.Node) bool {
		if !ast.IsArrayLiteralExpression(item) {
			return false
		}
		elements := item.AsArrayLiteralExpression().Elements.Nodes
		if len(elements) > 1 {
			return false
		}
		for _, element := range elements {
			if ast.IsSpreadElement(element) {
				return false
			}
		}
		return true
	}
	if ast.IsArrayLiteralExpression(value) {
		for _, element := range value.AsArrayLiteralExpression().Elements.Nodes {
			if !singleton(element) {
				return false
			}
		}
		return true
	}
	if ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(expressionOf(value)) {
		callee := expressionOf(value)
		callback := astkit.Argument(value, 0)
		if callee.Name().Text() == "map" && callback != nil && ast.IsArrowFunction(callback) {
			result := skipOuterExpressions(callback.Body())
			if singleton(result) {
				return true
			}
			if !ast.IsBlock(result) {
				return false
			}
			statements := tsx.Statements(result)
			return len(statements) == 1 &&
				ast.IsReturnStatement(statements[0]) &&
				statements[0].AsReturnStatement().Expression != nil &&
				singleton(statements[0].AsReturnStatement().Expression)
		}
		methodName := callee.Name().Text()
		return (methodName == "filter" || methodName == "slice") &&
			projectsSingletons(expressionOf(callee), typeChecker, depth+1)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		hasNodeFlag(parentOf(declaration), ast.NodeFlagsConst) &&
		declaration.Initializer() != nil &&
		projectsSingletons(declaration.Initializer(), typeChecker, depth+1) &&
		!elementsMayChange(declaration, typeChecker.GetSymbolAtLocation(value), typeChecker)
}

func projectsItem(callback *ast.Node, typeChecker *checker.Checker) bool {
	if callback == nil || !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) == 0 {
		return false
	}
	parameter := tsx.Parameters(callback)[0]
	body := skipOuterExpressions(callback.Body())
	if ast.IsBlock(body) {
		return false
	}
	var usesParameter func(node *ast.Node) bool
	usesParameter = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) {
			var symbol *ast.Symbol
			if ast.IsShorthandPropertyAssignment(parentOf(node)) && parentOf(node).Name() == node {
				symbol = typeChecker.GetShorthandAssignmentValueSymbol(parentOf(node))
			} else {
				symbol = typeChecker.GetSymbolAtLocation(node)
			}
			var binding *ast.Node
			if symbol != nil {
				binding = symbol.ValueDeclaration
			}
			return binding != nil &&
				sourceFileOf(binding) == sourceFileOf(parameter) &&
				binding.Pos() >= parameter.Pos() &&
				binding.End() <= parameter.End()
		}
		return tsx.ForEachChildUntil(node, usesParameter)
	}
	return usesParameter(body)
}

// iteratedCollection finds the collection a batch query iterates.
func iteratedCollection(value *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) *ast.Node {
	if ast.IsForOfStatement(owner) &&
		ast.IsVariableDeclarationList(owner.AsForInOrOfStatement().Initializer) &&
		collections.SameBinding(value, owner.AsForInOrOfStatement().Initializer.AsVariableDeclarationList().Declarations.Nodes[0].Name(), typeChecker) {
		return tsx.Unreparse(owner.AsForInOrOfStatement().Expression)
	}
	if !ast.IsArrowFunction(owner) && !ast.IsFunctionExpression(owner) {
		return nil
	}
	callback := sharedmisc.OutermostExpression(owner)
	call := parentOf(callback)
	if !ast.IsCallExpression(call) || !((astkit.Argument(call, 0) == callback && collections.IsStandardArrayCall(call, typeChecker)) ||
		collections.IsArrayFromMapper(call, callback, typeChecker)) {
		return nil
	}
	callee := expressionOf(call)
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return nil
	}
	method := ""
	if ast.IsPropertyAccessExpression(callee) {
		method = callee.Name().Text()
	} else if argument := tsx.Unreparse(callee.AsElementAccessExpression().ArgumentExpression); ast.IsStringLiteralLike(argument) {
		method = argument.Text()
	}
	if method == "" || method == "sort" || method == "toSorted" {
		return nil
	}
	parameterIndex := 0
	if method == "reduce" || method == "reduceRight" {
		parameterIndex = 1
	}
	parameters := tsx.Parameters(owner)
	if parameterIndex < len(parameters) {
		parameter := parameters[parameterIndex].Name()
		if parameter != nil && collections.SameBinding(value, parameter, typeChecker) {
			return collections.CallbackCollection(call)
		}
	}
	return nil
}

func sliceEnd(bound *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(bound)
	if !ast.IsCallExpression(value) || len(astkit.Arguments(value)) != 2 || !ast.IsPropertyAccessExpression(expressionOf(value)) {
		return value
	}
	callee := expressionOf(value)
	name, expression := callee.Name(), expressionOf(callee)
	if name.Text() != "min" || !ast.IsIdentifier(expression) || expression.Text() != "Math" {
		return value
	}
	var origin *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(expression); symbol != nil {
		origin = symbol.ValueDeclaration
	}
	if origin == nil || !rule.IsDefaultLibrary(typeChecker, sourceFileOf(origin)) {
		return value
	}
	arguments := astkit.Arguments(value)
	for index, argument := range arguments {
		if ast.IsPropertyAccessExpression(argument) &&
			argument.Name().Text() == "length" &&
			collections.SameBinding(receiver, expressionOf(argument), typeChecker) {
			return skipOuterExpressions(arguments[1-index])
		}
	}
	return value
}

// A bounded fetch in a drain loop can end on an empty page instead of a short page.
func isDrainPage(initializer *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsAwaitExpression(initializer) {
		return false
	}
	fetch := skipOuterExpressions(expressionOf(initializer))
	if !ast.IsCallExpression(fetch) || !ast.IsPropertyAccessExpression(expressionOf(fetch)) || expressionOf(fetch).Name().Text() != "findMany" {
		return false
	}
	_, hasBatchSize := collections.FixedBatchSize(collections.ReadProperty(astkit.Argument(fetch, 0), "take"), typeChecker)
	return hasBatchSize && ormorm.IsSequentialByDesign(fetch, owner)
}

// IsBatchCollection treats a nil expression as undefined; depth is 0 when the caller omits it.
func IsBatchCollection(expression *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker, depth int) bool {
	if expression == nil || depth > 8 {
		return false
	}
	value := skipOuterExpressions(expression)
	follows := func(child *ast.Node) bool { return IsBatchCollection(child, owner, typeChecker, depth+1) }
	if ast.IsIdentifier(value) {
		collection := iteratedCollection(value, owner, typeChecker)
		if collection != nil {
			return isDefaultLibraryArray(value, typeChecker) && !projectsSingletons(collection, typeChecker, 0)
		}
		initializer := collections.LocalInitializer(value, owner, typeChecker)
		if initializer == nil {
			return false
		}
		if isPageScan(owner) && ast.IsAwaitExpression(initializer) && hasShortPageExit(value, owner, typeChecker) {
			return true
		}
		if isDrainPage(initializer, owner, typeChecker) {
			return true
		}
		return follows(initializer)
	}
	if ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(expressionOf(value)) {
		callee := expressionOf(value)
		methodName := callee.Name().Text()
		if (methodName == "map" || methodName == "flatMap" || methodName == "filter") && collections.IsStandardArrayCall(value, typeChecker) {
			return (methodName == "filter" || projectsItem(astkit.Argument(value, 0), typeChecker)) &&
				follows(expressionOf(callee))
		}
		if methodName == "slice" &&
			ast.IsForStatement(owner) &&
			owner.AsForStatement().Incrementor != nil &&
			ast.IsBinaryExpression(owner.AsForStatement().Incrementor) &&
			owner.AsForStatement().Incrementor.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusEqualsToken &&
			len(astkit.Arguments(value)) == 2 {
			arguments := astkit.Arguments(value)
			start, bound := arguments[0], arguments[1]
			incrementor := owner.AsForStatement().Incrementor.AsBinaryExpression()
			end := sliceEnd(bound, expressionOf(callee), typeChecker)
			stride, hasStride := collections.FixedBatchSize(tsx.Unreparse(incrementor.Right), typeChecker)
			if !hasStride || !collections.SameBinding(start, incrementor.Left, typeChecker) ||
				!ast.IsBinaryExpression(end) ||
				end.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken ||
				!collections.SameBinding(start, end.AsBinaryExpression().Left, typeChecker) {
				return false
			}
			endStride, hasEndStride := collections.FixedBatchSize(tsx.Unreparse(end.AsBinaryExpression().Right), typeChecker)
			return hasEndStride && endStride == stride && collections.IsStandardArrayCall(value, typeChecker)
		}
	}
	if ast.IsCallExpression(value) &&
		ast.IsPropertyAccessExpression(expressionOf(value)) &&
		len(astkit.Arguments(value)) == 1 &&
		expressionOf(value).Name().Text() == "from" &&
		ast.IsIdentifier(expressionOf(expressionOf(value))) &&
		expressionOf(expressionOf(value)).Text() == "Array" {
		var origin *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(expressionOf(expressionOf(value))); symbol != nil {
			origin = symbol.ValueDeclaration
		}
		return origin != nil && rule.IsDefaultLibrary(typeChecker, sourceFileOf(origin)) && follows(astkit.Arguments(value)[0])
	}
	if ast.IsArrayLiteralExpression(value) &&
		len(value.AsArrayLiteralExpression().Elements.Nodes) == 1 &&
		ast.IsSpreadElement(value.AsArrayLiteralExpression().Elements.Nodes[0]) {
		return follows(tsx.Unreparse(value.AsArrayLiteralExpression().Elements.Nodes[0].Expression()))
	}
	if ast.IsNewExpression(value) &&
		len(astkit.Arguments(value)) == 1 &&
		ast.IsIdentifier(expressionOf(value)) &&
		expressionOf(value).Text() == "Set" {
		var origin *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(expressionOf(value)); symbol != nil {
			origin = symbol.ValueDeclaration
		}
		return origin != nil && rule.IsDefaultLibrary(typeChecker, sourceFileOf(origin)) && follows(astkit.Arguments(value)[0])
	}
	return false
}

// isDefaultLibraryArray reports whether the value's type is the standard Array or ReadonlyArray.
func isDefaultLibraryArray(value *ast.Node, typeChecker *checker.Checker) bool {
	typeSymbol := typeChecker.GetTypeAtLocation(value).Symbol()
	if typeSymbol == nil || (typeSymbol.Name != "Array" && typeSymbol.Name != "ReadonlyArray") {
		return false
	}
	for _, declaration := range typeSymbol.Declarations {
		if rule.IsDefaultLibrary(typeChecker, sourceFileOf(declaration)) {
			return true
		}
	}
	return false
}

func prismaMapArm(value *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	callback := astkit.Argument(value, 0)
	if callback == nil ||
		!ast.IsArrowFunction(callback) ||
		len(tsx.Parameters(callback)) == 0 ||
		!ast.IsIdentifier(tsx.Parameters(callback)[0].Name()) {
		return false
	}
	filter := skipOuterExpressions(callback.Body())
	// `OR: page.map((row) => filterFor(row.id, row.since))` builds one arm per row through a
	// helper.
	if ast.IsCallExpression(filter) && projectsItem(callback, typeChecker) {
		return true
	}
	if !ast.IsObjectLiteralExpression(filter) {
		return false
	}
	for _, field := range filter.AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(field) || ast.IsComputedPropertyName(field.Name()) {
			continue
		}
		initializer := tsx.Unreparse(field.AsPropertyAssignment().Initializer)
		if tsx.Unreparse(collections.ReadProperty(filter, field.Name().Text())) == initializer &&
			ast.IsPropertyAccessExpression(initializer) &&
			collections.SameBinding(expressionOf(initializer), tsx.Parameters(callback)[0].Name(), typeChecker) {
			return true
		}
	}
	return false
}

func isPrismaBatchProperty(name string, value *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker, compoundDepth int) bool {
	if name != "NOT" && name != "AND" && name != "OR" && IsBatchCollection(collections.ReadProperty(value, "in"), owner, typeChecker, 0) {
		return true
	}
	if compoundDepth >= maximumCompoundSelectorDepth {
		return false
	}
	prisma := "Prisma"
	// A single AND arm restricts the whole query. Every OR arm must be restricted.
	if name == "AND" {
		arms := []*ast.Node{value}
		if ast.IsArrayLiteralExpression(value) {
			arms = value.AsArrayLiteralExpression().Elements.Nodes
		}
		for _, arm := range arms {
			if ast.IsObjectLiteralExpression(skipOuterExpressions(arm)) &&
				BatchPredicate(arm, owner, typeChecker, &prisma, compoundDepth+1) {
				return true
			}
		}
		return false
	}
	if name != "OR" {
		return false
	}
	if ast.IsArrayLiteralExpression(value) {
		return BatchPredicate(value, owner, typeChecker, &prisma, compoundDepth+1)
	}
	return ast.IsCallExpression(value) &&
		ast.IsPropertyAccessExpression(expressionOf(value)) &&
		expressionOf(value).Name().Text() == "map" &&
		IsBatchCollection(value, owner, typeChecker, 0) &&
		prismaMapArm(value, owner, typeChecker)
}

func isTypeormInProperty(value *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(value) ||
		len(astkit.Arguments(value)) != 1 ||
		!IsBatchCollection(astkit.Arguments(value)[0], owner, typeChecker, 0) {
		return false
	}
	var declaration *ast.Node
	if signature := typeChecker.GetResolvedSignature(value); signature != nil {
		declaration = signature.Declaration()
	}
	var declaredName *ast.Node
	if declaration != nil && ast.IsFunctionLike(declaration) {
		declaredName = declaration.Name()
	}
	return declaration != nil &&
		declaredName != nil &&
		!ast.IsComputedPropertyName(declaredName) &&
		declaredName.Text() == "In" &&
		strings.Contains(system.NormalizeSlashes(sourceFileOf(declaration).FileName()), "/node_modules/typeorm/")
}

func isMedusaBatchProperty(name string, value *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker, compoundDepth int) bool {
	if compoundDepth < maximumCompoundSelectorDepth &&
		(name == "$and" || name == "$or") &&
		ast.IsArrayLiteralExpression(value) &&
		len(value.AsArrayLiteralExpression().Elements.Nodes) > 0 {
		medusa := "Medusa"
		armBatches := func(arm *ast.Node) bool {
			return ast.IsObjectLiteralExpression(arm) && BatchPredicate(arm, owner, typeChecker, &medusa, compoundDepth+1)
		}
		for _, arm := range value.AsArrayLiteralExpression().Elements.Nodes {
			if name == "$and" && armBatches(arm) {
				return true
			}
			if name != "$and" && !armBatches(arm) {
				return false
			}
		}
		return name != "$and"
	}
	return !strings.HasPrefix(name, "$") &&
		(IsBatchCollection(value, owner, typeChecker, 0) || IsBatchCollection(collections.ReadProperty(value, "$in"), owner, typeChecker, 0))
}

// BatchPredicate treats a nil predicate as undefined, and likewise a nil family; compoundDepth is 0 when the caller
// omits it.
func BatchPredicate(predicate *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker, family *string, compoundDepth int) bool {
	if predicate == nil {
		return false
	}
	predicate = skipOuterExpressions(predicate)
	familyName := ""
	if family != nil {
		familyName = *family
	}
	if familyName == "Medusa" && ast.IsIdentifier(predicate) {
		selector := sharedmisc.SingleUseConstValue(predicate, typeChecker, nil)
		return selector != nil &&
			ast.IsObjectLiteralExpression(selector) &&
			BatchPredicate(selector, owner, typeChecker, family, compoundDepth)
	}
	// TypeORM WHERE arrays are disjunctions. One unrestricted arm broadens the entire match.
	if ast.IsArrayLiteralExpression(predicate) {
		items := predicate.AsArrayLiteralExpression().Elements.Nodes
		if len(items) == 0 {
			return false
		}
		for _, item := range items {
			if !BatchPredicate(item, owner, typeChecker, family, compoundDepth) {
				return false
			}
		}
		return true
	}
	if !ast.IsObjectLiteralExpression(predicate) {
		return false
	}
	seen := map[string]bool{}
	properties := predicate.AsObjectLiteralExpression().Properties.Nodes
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		propertyName := property.Name()
		if propertyName == nil || ast.IsComputedPropertyName(propertyName) {
			return false
		}
		name := propertyName.Text()
		if seen[name] {
			continue
		}
		seen[name] = true
		if familyName == "Medusa" && ast.IsShorthandPropertyAssignment(property) && property.AsShorthandPropertyAssignment().ObjectAssignmentInitializer == nil {
			if !strings.HasPrefix(name, "$") && IsBatchCollection(propertyName, owner, typeChecker, 0) {
				return true
			}
			continue
		}
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		value := skipOuterExpressions(tsx.Unreparse(property.AsPropertyAssignment().Initializer))
		if familyName == "Prisma" && isPrismaBatchProperty(name, value, owner, typeChecker, compoundDepth) {
			return true
		}
		if familyName == "TypeORM" && isTypeormInProperty(value, owner, typeChecker) {
			return true
		}
		if familyName == "Medusa" && isMedusaBatchProperty(name, value, owner, typeChecker, compoundDepth) {
			return true
		}
	}
	return false
}
