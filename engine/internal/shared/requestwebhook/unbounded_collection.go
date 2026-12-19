// Port of lib/performance/request/unbounded-collection.ts.
package requestwebhook

import (
	"math"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormcartesian2"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Decides whether the collection handed to Promise.all can grow without a bound: request input, query
// results and transforms of them, unless a tuple type, a literal or a truncation caps it.

// COLLECTION_TRANSFORMS is only read for membership.
var COLLECTION_TRANSFORMS = map[string]bool{"map": true, "flatMap": true, "filter": true, "sort": true, "toSorted": true, "reverse": true, "toReversed": true}
var collectionSources = map[string]bool{"findMany": true, "find": true, "readdir": true}

var requestIdentifier = jsre.MustCompile(`^(?:req|request)$`, "")

// isUndefinedSeparator: depth starts at 0.
func isUndefinedSeparator(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if !ast.IsIdentifier(value) {
		return false
	}
	if value.Text() == "undefined" {
		return coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
	}
	if depth >= requestsql.MAX_SOURCE_DEPTH {
		return false
	}
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(value, typeChecker); symbol != nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	source := requestsql.ConstSource(value, typeChecker)
	return source != nil && isUndefinedSeparator(source, typeChecker, depth+1)
}

// literalSliceIndex returns ok false where the TypeScript returns undefined.
func literalSliceIndex(expression *ast.Node) (float64, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsNumericLiteral(value) {
		index, ok := jskit.ToNumber(strings.ReplaceAll(value.Text(), "_", ""))
		if ok && !math.IsInf(index, 0) && !math.IsNaN(index) {
			return math.Trunc(index), true
		}
	}
	if ast.IsPrefixUnaryExpression(value) {
		prefix := value.AsPrefixUnaryExpression()
		operand := sharedmisc.UnwrapExpression(prefix.Operand)
		if !ast.IsNumericLiteral(operand) {
			return 0, false
		}
		index, ok := literalSliceIndex(operand)
		if !ok {
			return 0, false
		}
		if prefix.Operator == ast.KindMinusToken {
			return -index, true
		}
		if prefix.Operator == ast.KindPlusToken {
			return index, true
		}
	}
	return 0, false
}

func sliceCanPreserveUnboundedSize(call *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	var start, end *ast.Node
	if len(arguments) > 0 {
		start = arguments[0]
	}
	if len(arguments) > 1 {
		end = arguments[1]
	}
	startIndex, startKnown := 0.0, true
	if !(start == nil || coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(start), "undefined", typeChecker)) {
		startIndex, startKnown = literalSliceIndex(start)
	}
	// A negative start caps the tail length. A negative end only drops items from that tail.
	if !startKnown || startIndex < 0 {
		return false
	}
	if end == nil || coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(end), "undefined", typeChecker) {
		return true
	}
	endIndex, endKnown := literalSliceIndex(end)
	return endKnown && endIndex < 0
}

// isRequestReference: allowProperties defaults to false in the TypeScript.
func isRequestReference(expression *ast.Node, typeChecker *checker.Checker, depth int, allowProperties bool) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if allowProperties && (ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value)) {
		return isRequestReference(value.Expression(), typeChecker, depth, allowProperties)
	}
	if allowProperties && ast.IsAwaitExpression(value) {
		return isRequestReference(value.Expression(), typeChecker, depth, allowProperties)
	}
	if allowProperties && ast.IsCallExpression(value) {
		return isRequestJsonCall(value, typeChecker, depth)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	source := requestsql.ConstSource(value, typeChecker)
	if source != nil {
		return depth < requestsql.MAX_SOURCE_DEPTH && isRequestReference(source, typeChecker, depth+1, allowProperties)
	}
	return requestIdentifier.Test(value.Text())
}

func isRequestJsonCall(call *ast.Node, typeChecker *checker.Checker, depth int) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if len(tsx.Arguments(call)) != 0 || !(ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee)) {
		return false
	}
	member, ok := coresyntaxast.StaticMemberName(callee)
	return ok && member == "json" && isRequestReference(callee.Expression(), typeChecker, depth, false)
}

func hasRequestArrayLikeLength(input *ast.Node, typeChecker *checker.Checker, depth int) bool {
	literal := sharedmisc.UnwrapExpression(input)
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	// An unknown key, spread, or supplied prototype can install an iterator and bypass the length.
	for _, property := range literal.Properties() {
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok || name == "__proto__" {
			return false
		}
	}
	property, unknown := coresyntaxast.EffectiveProperty(literal, "length", nil, 0)
	if property == nil || unknown {
		return false
	}
	var length *ast.Node
	if ast.IsPropertyAssignment(property) {
		length = property.Initializer()
	} else if ast.IsShorthandPropertyAssignment(property) {
		length = property.Name()
	}
	return length != nil &&
		isRequestReference(length, typeChecker, depth, true) &&
		typeChecker.GetTypeAtLocation(length).Flags()&checker.TypeFlagsNumberLike != 0
}

func flatMapExpandsRequestCollection(call *ast.Node, typeChecker *checker.Checker, depth int, trustTupleBound bool) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	callback := sharedmisc.UnwrapExpression(arguments[0])
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return false
	}
	isUnboundedArray := func(result *ast.Node) bool {
		return IsUnboundedCollection(result, typeChecker, depth, trustTupleBound) &&
			typeChecker.IsArrayType(typeChecker.GetTypeAtLocation(result))
	}
	if ast.IsBlock(callback.Body()) {
		return requestsql.ContainsMatchingNode(callback.Body(), func(node *ast.Node) bool {
			return ast.IsReturnStatement(node) && node.Expression() != nil && isUnboundedArray(node.Expression())
		}, true)
	}
	return isUnboundedArray(callback.Body())
}

// The array literal a synchronous callback always returns, when its body is nothing else. Returns nil where the
// TypeScript returns undefined.
func flatMapLiteralResult(call *ast.Node) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	callback := collections.SyncCallback(arguments[0])
	if callback == nil || callback.Body() == nil {
		return nil
	}
	var result *ast.Node
	if ast.IsBlock(callback.Body()) {
		statements := tsx.Statements(callback.Body())
		if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
			result = statements[0].Expression()
		}
	} else {
		result = callback.Body()
	}
	value := sharedmisc.UnwrapExpression(result)
	if value != nil && ast.IsArrayLiteralExpression(value) {
		return value
	}
	return nil
}

// A short literal without spreads adds a fixed number of items per input, whatever they hold.
func flatMapReturnsSmallLiteral(call *ast.Node) bool {
	literal := flatMapLiteralResult(call)
	if literal == nil {
		return false
	}
	elements := literal.Elements()
	if len(elements) > collections.SmallLiteralLimit {
		return false
	}
	for _, element := range elements {
		if ast.IsSpreadElement(element) {
			return false
		}
	}
	return true
}

const SCALAR_TYPE_FLAGS = checker.TypeFlagsStringLike |
	checker.TypeFlagsNumberLike |
	checker.TypeFlagsBigIntLike |
	checker.TypeFlagsBooleanLike |
	checker.TypeFlagsESSymbolLike |
	checker.TypeFlagsUndefined |
	checker.TypeFlagsNull

// An allowlist: `any`, `unknown`, type parameters and object types can all stand for an array.
func isNeverFlattened(typeAdapter *checker.Type, typeChecker *checker.Checker) bool {
	if typeAdapter.IsUnion() {
		for _, member := range typeAdapter.Types() {
			if !isNeverFlattened(member, typeChecker) {
				return false
			}
		}
		return true
	}
	if typeAdapter.Flags()&SCALAR_TYPE_FLAGS != 0 {
		return true
	}
	// PromiseLike is structural, so an array with a `then` method satisfies it and is still flattened.
	symbol := typeAdapter.Symbol()
	return symbol != nil && symbol.Name == "Promise" && ormcartesian2.HasPromiseType(typeAdapter, typeChecker)
}

// flatMap flattens arrays only, so a scalar or a Promise adds exactly one item per input.
func flatMapReturnsNonArrays(call *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	signatures := typeChecker.GetCallSignatures(typeChecker.GetTypeAtLocation(arguments[0]))
	if len(signatures) == 0 {
		return false
	}
	for _, signature := range signatures {
		if !isNeverFlattened(typeChecker.GetReturnTypeOfSignature(signature), typeChecker) {
			return false
		}
	}
	return true
}

func directlyUsesCollection(statement *ast.Node, identifier *ast.Node, typeChecker *checker.Checker) bool {
	var expression *ast.Node
	if ast.IsExpressionStatement(statement) || ast.IsReturnStatement(statement) {
		expression = statement.Expression()
	}
	if ast.IsVariableStatement(statement) {
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 1 {
			expression = declarations[0].Initializer()
		}
	}

	root := sharedmisc.UnwrapExpression(expression)
	if root != nil && ast.IsAwaitExpression(root) {
		root = sharedmisc.UnwrapExpression(root.Expression())
	}
	if root == nil || !ast.IsCallExpression(root) || len(tsx.Arguments(root)) != 1 {
		return false
	}
	if !requestsql.IsGlobalMethodCall(root, "Promise", "all", typeChecker) {
		return false
	}

	mapping := PromiseAllInput(tsx.Arguments(root)[0])
	if mapping == identifier {
		return true
	}
	if !ast.IsCallExpression(mapping) || len(tsx.Arguments(mapping)) != 1 {
		return false
	}
	callee := sharedmisc.UnwrapExpression(mapping.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	if name, ok := coresyntaxast.StaticMemberName(callee); !ok || name != "map" || sharedmisc.UnwrapExpression(callee.Expression()) != identifier {
		return false
	}
	// Evaluating a callback factory or a second argument could grow the array before map reads its length.
	callback := sharedmisc.UnwrapExpression(tsx.Arguments(mapping)[0])
	return ast.IsIdentifier(callback) || ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)
}

// precedingCollectionStatement returns nil where the TypeScript returns undefined.
func precedingCollectionStatement(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	statement := tsx.FindAncestor(identifier, func(node *ast.Node) bool {
		parent := tsx.Parent(node)
		return parent != nil && ast.IsBlock(parent)
	})
	if statement == nil || !ast.IsBlock(tsx.Parent(statement)) || !directlyUsesCollection(statement, identifier, typeChecker) {
		return nil
	}
	statements := tsx.Statements(tsx.Parent(statement))
	for index, candidate := range statements {
		if index+1 < len(statements) && statements[index+1] == statement {
			return candidate
		}
	}
	return nil
}

func IsFreshLiteralAlias(identifier *ast.Node, checkerAdapter *checker.Checker) bool {
	previous := precedingCollectionStatement(identifier, checkerAdapter)
	if previous == nil || !ast.IsVariableStatement(previous) {
		return false
	}
	declarations := previous.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return false
	}
	declaration := declarations[0]
	symbol := requestsql.ValueSymbol(identifier, checkerAdapter)
	if symbol == nil || len(symbol.Declarations) == 0 || symbol.Declarations[0] != declaration {
		return false
	}
	source := requestsql.ConstSource(identifier, checkerAdapter)
	if source == nil || !ast.IsArrayLiteralExpression(source) {
		return false
	}
	for _, element := range source.Elements() {
		if ast.IsSpreadElement(element) {
			return false
		}
	}
	return true
}

func DirectlyTruncatedBeforeUse(identifier *ast.Node, checkerAdapter *checker.Checker) bool {
	previous := precedingCollectionStatement(identifier, checkerAdapter)
	if previous == nil || !ast.IsExpressionStatement(previous) {
		return false
	}
	call := sharedmisc.UnwrapExpression(previous.Expression())
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 {
		return false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	if name, ok := coresyntaxast.StaticMemberName(callee); !ok || name != "splice" {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	symbol := requestsql.ValueSymbol(identifier, checkerAdapter)
	if symbol == nil || !ast.IsIdentifier(receiver) || requestsql.ValueSymbol(receiver, checkerAdapter) != symbol {
		return false
	}
	start, known := literalSliceIndex(tsx.Arguments(call)[0])
	// Array.splice(start) retains at most start elements for a nonnegative start.
	if !known || start < 0 {
		return false
	}
	owner, ok := collections.StandardInterface(call, checkerAdapter)
	return ok && owner == "Array"
}

// isDeclaredReadonlyTupleMember: hasMember is false where the TypeScript passes undefined as the member.
func isDeclaredReadonlyTupleMember(owner *ast.Node, member string, hasMember bool, typeChecker *checker.Checker) bool {
	receiver := owner
	for ast.IsParenthesizedExpression(receiver) || ast.IsPropertyAccessExpression(receiver) || ast.IsElementAccessExpression(receiver) {
		receiver = tsx.Unreparse(receiver.Expression())
	}
	// Trust the declared property of a direct parameter, not a tuple asserted on an input or receiver.
	if !ast.IsIdentifier(receiver) {
		return false
	}
	var root *ast.Node
	if symbol := requestsql.ValueSymbol(receiver, typeChecker); symbol != nil && len(symbol.Declarations) > 0 {
		root = symbol.Declarations[0]
	}
	if root == nil || !ast.IsParameterDeclaration(root) || !hasMember {
		return false
	}
	receiverType := typeChecker.GetTypeAtLocation(owner)
	if receiverType.IsUnion() {
		return false
	}
	property := typeChecker.GetPropertyOfType(receiverType, member)
	return property != nil && len(property.Declarations) == 1 &&
		collections.HasSmallReadonlyTuple(collections.DeclaredTypeNode(property.Declarations[0]))
}

// A tuple property read directly, or through `const` aliases and object destructuring. depth defaults to 0.
func HasDeclaredReadonlyTupleBound(expression *ast.Node, checkerAdapter *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		member, ok := coresyntaxast.StaticMemberName(value)
		return isDeclaredReadonlyTupleMember(value.Expression(), member, ok, checkerAdapter)
	}
	if !ast.IsIdentifier(value) || depth >= requestsql.MAX_SOURCE_DEPTH {
		return false
	}
	source := requestsql.ConstSource(value, checkerAdapter)
	if source == nil {
		return false
	}
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(value, checkerAdapter); symbol != nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration == nil || !ast.IsBindingElement(declaration) {
		return HasDeclaredReadonlyTupleBound(source, checkerAdapter, depth+1)
	}
	// A destructuring default can supply a value the tuple type says nothing about.
	if declaration.Initializer() != nil {
		return false
	}
	member, hasMember := value.Text(), true
	if propertyName := declaration.AsBindingElement().PropertyName; propertyName != nil {
		member, hasMember = coresyntaxast.StaticPropertyName(propertyName, nil)
	}
	return isDeclaredReadonlyTupleMember(source, member, hasMember, checkerAdapter)
}

// A tuple's length says nothing about what is read out of it or flattened from it, so those paths
// stop trusting tuple bounds. depth defaults to 0 and trustTupleBound to true.
func IsUnboundedCollection(expression *ast.Node, checkerAdapter *checker.Checker, depth int, trustTupleBound bool) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if trustTupleBound && HasDeclaredReadonlyTupleBound(value, checkerAdapter, 0) {
		return false
	}
	if ast.IsIdentifier(value) {
		source := requestsql.ConstSource(value, checkerAdapter)
		if source == nil {
			return requestIdentifier.Test(value.Text())
		}
		var declaration *ast.Node
		if symbol := requestsql.ValueSymbol(value, checkerAdapter); symbol != nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
		isDestructured := declaration != nil && ast.IsBindingElement(declaration)
		return depth < requestsql.MAX_SOURCE_DEPTH &&
			!DirectlyTruncatedBeforeUse(value, checkerAdapter) &&
			IsUnboundedCollection(source, checkerAdapter, depth+1, trustTupleBound && !isDestructured)
	}
	if ast.IsArrayLiteralExpression(value) {
		for _, element := range value.Elements() {
			if ast.IsSpreadElement(element) && IsUnboundedCollection(element.Expression(), checkerAdapter, depth, trustTupleBound) {
				return true
			}
		}
		return false
	}
	if ast.IsAwaitExpression(value) {
		return IsUnboundedCollection(value.Expression(), checkerAdapter, depth, trustTupleBound)
	}
	if ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		return IsUnboundedCollection(value.Expression(), checkerAdapter, depth, false)
	}
	return ast.IsCallExpression(value) && isUnboundedCollectionCall(value, checkerAdapter, depth, trustTupleBound)
}

func isUnboundedCollectionCall(value *ast.Node, typeChecker *checker.Checker, depth int, trustTupleBound bool) bool {
	callee := sharedmisc.UnwrapExpression(value.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	method, hasMethod := coresyntaxast.StaticMemberName(callee)
	if !hasMethod {
		return false
	}
	arguments := tsx.Arguments(value)
	if method == "from" && coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "Array", typeChecker) {
		return len(arguments) > 0 &&
			(IsUnboundedCollection(arguments[0], typeChecker, depth, trustTupleBound) ||
				hasRequestArrayLikeLength(arguments[0], typeChecker, depth))
	}
	if (method == "keys" || method == "values" || method == "entries") &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "Object", typeChecker) {
		return len(arguments) > 0 && isRequestReference(arguments[0], typeChecker, depth, true)
	}
	if collectionSources[method] {
		owner := ""
		if method == "find" {
			owner, _ = collections.StandardInterface(value, typeChecker)
		}
		if owner != "Array" && owner != "ReadonlyArray" {
			return true
		}
		// A request batch can itself be unbounded. The size of an outer transformed list says nothing
		// about the size of each element it produces.
		selectedType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(value))
		return typeChecker.IsArrayType(selectedType) && isRequestReference(callee.Expression(), typeChecker, depth, true)
	}
	if method == "json" {
		return isRequestJsonCall(value, typeChecker, depth)
	}
	if method == "split" {
		if len(arguments) == 0 || ast.IsSpreadElement(arguments[0]) {
			return false
		}
		separator := arguments[0]
		var limit *ast.Node
		if len(arguments) > 1 {
			limit = arguments[1]
		}
		return !isUndefinedSeparator(separator, typeChecker, 0) &&
			(limit == nil || coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(limit), "undefined", typeChecker)) &&
			IsUnboundedCollection(callee.Expression(), typeChecker, depth, trustTupleBound)
	}
	// Empty output does not undo work already started by an upstream eager transform.
	if method == "flatMap" {
		if literal := flatMapLiteralResult(value); literal != nil && len(literal.Elements()) == 0 &&
			isRequestReference(callee.Expression(), typeChecker, depth, true) {
			return false
		}
	}
	// With fixed output per input, flatMap keeps its receiver's bound. Not on paths that already
	// stopped trusting tuples, such as a later flatMap that expands what these literals hold.
	if method == "flatMap" &&
		trustTupleBound &&
		(flatMapReturnsSmallLiteral(value) || flatMapReturnsNonArrays(value, typeChecker)) {
		return IsUnboundedCollection(callee.Expression(), typeChecker, depth, trustTupleBound)
	}
	// A transform's receiver determines its input size. Callback captures and other arguments do not.
	// Any other flatMap is the exception: a fixed number of callbacks can each return any number of items.
	if (COLLECTION_TRANSFORMS[method] || (method == "slice" && sliceCanPreserveUnboundedSize(value, typeChecker))) &&
		IsUnboundedCollection(callee.Expression(), typeChecker, depth, trustTupleBound && method != "flatMap") {
		return true
	}
	return method == "flatMap" && flatMapExpandsRequestCollection(value, typeChecker, depth, trustTupleBound)
}

func PromiseAllInput(expression *ast.Node) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if !ast.IsSpreadElement(value) {
		return value
	}
	spread := sharedmisc.UnwrapExpression(value.Expression())
	if !ast.IsArrayLiteralExpression(spread) || len(spread.Elements()) != 1 {
		return value
	}
	element := spread.Elements()[0]
	if ast.IsOmittedExpression(element) || ast.IsSpreadElement(element) {
		return value
	}
	return sharedmisc.UnwrapExpression(element)
}
