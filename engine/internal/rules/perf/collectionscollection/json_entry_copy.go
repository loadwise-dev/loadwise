package collectionscollection

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// In (acc, ...[key, value]), key is the entire entry and value is the
// iteration index. Distinct entry tuples can stringify to the same key.
func hasDirectEntryParameters(callback *ast.Node) bool {
	if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 2 {
		return false
	}
	for _, parameter := range tsx.Parameters(callback) {
		if parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return false
		}
	}
	return true
}

// Object.entries emits each own key once. When every return adds that very
// key, the next spread copies one more property regardless of the value.
func copiesJSONEntries(input, callback *ast.Node, copies []*ast.Node, context *rule.Context) bool {
	if !hasDirectEntryParameters(callback) {
		return false
	}
	typeChecker := context.Checker
	source := collections.EnumeratedArgument(input, typeChecker)
	if source == nil || !ast.IsIdentifier(source) || input.Expression().Name().Text() != "entries" {
		return false
	}
	accumulator, entry := tsx.Parameters(callback)[0], tsx.Parameters(callback)[1]
	if !ast.IsArrayBindingPattern(entry.Name()) || len(entry.Name().Elements()) != 2 {
		return false
	}
	for _, element := range entry.Name().Elements() {
		if !ast.IsBindingElement(element) || !ast.IsIdentifier(element.Name()) || element.Initializer() != nil || element.AsBindingElement().DotDotDotToken != nil {
			return false
		}
	}
	key, value := entry.Name().Elements()[0], entry.Name().Elements()[1]
	results := make(map[*ast.Node]bool, len(copies))
	converted := false
	for _, spread := range copies {
		result := tsx.Parent(spread)
		if !ast.IsObjectLiteralExpression(result) || len(result.Properties()) != 2 || result.Properties()[0] != spread {
			return false
		}
		field := result.Properties()[1]
		if !ast.IsPropertyAssignment(field) || !ast.IsComputedPropertyName(field.Name()) || !refersToParameter(field.Name().Expression(), key, typeChecker) {
			return false
		}
		results[result] = true
		item := field.Initializer()
		if refersToParameter(item, value, typeChecker) {
			continue
		}
		if ast.IsConditionalExpression(item) {
			branch := item.AsConditionalExpression()
			if !refersToParameter(branch.Condition, value, typeChecker) || !refersToParameter(branch.WhenFalse, value, typeChecker) {
				return false
			}
			item = branch.WhenTrue
		}
		if !ast.IsCallExpression(item) || len(tsx.Arguments(item)) != 1 || !refersToParameter(tsx.Arguments(item)[0], value, typeChecker) ||
			!(requestsql.IsGlobalMethodCall(item, "JSON", "parse", typeChecker) || requestsql.IsGlobalMethodCall(item, "JSON", "stringify", typeChecker)) {
			return false
		}
		converted = true
	}
	// preservesPrefix permits pass-through returns. Here, even a single
	// pass-through branch could select just a fixed handful of keys.
	if !converted || !preservesPrefix(callback, results, typeChecker) ||
		len(coresyntaxast.ReferencesOf(accumulator.Name(), callback.Body(), typeChecker)) != len(copies) {
		return false
	}
	writes := collections.WrittenBindings(callback.Body(), typeChecker)
	return writes.Reassigned.Len() == 0 && writes.Mutated.Len() == 0 && dynamicJSONRecord(source, callback, context)
}

func dynamicJSONRecord(source, callback *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	root := astkit.ValueDeclaration(source, typeChecker)
	if root == nil || !ast.IsParameterDeclaration(root) || root.Initializer() != nil ||
		root.Parent != tsx.FindAncestor(tsx.Parent(callback), ast.IsFunctionLike) ||
		readsRecursiveWidth(root.Parent.Body(), root, callback, typeChecker) ||
		collections.WrittenBindings(root.Parent.Body(), typeChecker).Reassigned.Has(typeChecker.GetSymbolAtLocation(source)) ||
		ormprisma.CollectionProvenance(source, context).Size == collectionanalysis.CollectionSizeBounded {
		return false
	}
	inputType := typeChecker.GetTypeAtLocation(source)
	openRecord := false
	for _, index := range typeChecker.GetIndexInfosOfType(inputType) {
		if index.KeyType().Flags()&checker.TypeFlagsString != 0 {
			openRecord = true
		}
	}
	// An untyped parameter alone says nothing about width. Look for a caller
	// transforming the values of another record, one per iteration.
	if !openRecord && inputType.Flags()&checker.TypeFlagsAny == 0 {
		return false
	}
	position := slices.Index(tsx.Parameters(root.Parent), root)
	callers := requestnode.CallersOf(context, root.Parent)
	for _, call := range callers {
		if position < 0 || position >= len(tsx.Arguments(call)) {
			continue
		}
		argument := tsx.Arguments(call)[position]
		if ormprisma.CollectionProvenance(argument, context).Size == collectionanalysis.CollectionSizeBounded {
			continue
		}
		if openRecord {
			return true
		}
		loop := collections.FindRepeatOwner(call, typeChecker)
		if loop == nil || !ast.IsForOfStatement(loop) {
			continue
		}
		items := loop.AsForInOrOfStatement().Expression
		record := collections.EnumeratedArgument(items, typeChecker)
		pair := collections.ElementBinding(loop)
		if record == nil || items.Expression().Name().Text() != "entries" || !ast.IsIdentifier(record) ||
			pair == nil || !ast.IsArrayBindingPattern(pair) || len(pair.Elements()) != 2 {
			continue
		}
		child := pair.Elements()[1]
		if !ast.IsBindingElement(child) || child.Initializer() != nil || child.AsBindingElement().DotDotDotToken != nil ||
			!ast.IsIdentifier(child.Name()) || !forwardsEntryValue(argument, child, typeChecker) {
			continue
		}
		if loop.AsForInOrOfStatement().Initializer.Flags&ast.NodeFlagsConst == 0 &&
			collections.WrittenBindings(loop, typeChecker).Reassigned.Has(typeChecker.GetSymbolAtLocation(child.Name())) {
			continue
		}
		if ormprisma.CollectionProvenance(record, context).Size != collectionanalysis.CollectionSizeBounded {
			return true
		}
	}
	return openRecord && len(callers) == 0
}

// Merely mentioning the entry inside an argument doesn't preserve its width.
// A conversion can replace it with a scalar or a fixed set of properties.
func forwardsEntryValue(argument, entry *ast.Node, typeChecker *checker.Checker) bool {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if ast.IsAwaitExpression(value) {
		call := ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
		if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || len(tsx.Arguments(call)) != 1 ||
			!requestsql.IsGlobalMethodCall(call, "Promise", "resolve", typeChecker) {
			return false
		}
		value = tsx.Arguments(call)[0]
	}
	return refersToParameter(value, entry, typeChecker)
}
