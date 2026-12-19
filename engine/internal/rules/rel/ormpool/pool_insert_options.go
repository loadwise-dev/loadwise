// Port of lib/performance/orm/pool-insert-options.ts.
// Which operations on a tracked mysql2 options literal preserve its selected value: the known methods
// that cannot run code which rewrites it, the escapes and hooks that may, and the array-like `length`
// that `Array.from` converts without running user code.
package ormpool

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// trackedLiteral is TrackedLiteral of pool-insert-options.ts: an ObjectLiteralExpression or ArrayLiteralExpression.
type trackedLiteral = *ast.Node

var readonlyObjectMethods = map[string]bool{
	"freeze":                    true,
	"seal":                      true,
	"preventExtensions":         true,
	"keys":                      true,
	"getOwnPropertyNames":       true,
	"getOwnPropertySymbols":     true,
	"getPrototypeOf":            true,
	"isFrozen":                  true,
	"isSealed":                  true,
	"isExtensible":              true,
	"hasOwn":                    true,
	"getOwnPropertyDescriptor":  true,
	"getOwnPropertyDescriptors": true,
	"is":                        true,
}

// These read own property values, so an accessor declared in the literal runs and can rewrite the
// selected property through `this`. They preserve only an accessor-free literal.
var valueReadingObjectMethods = map[string]bool{"values": true, "entries": true}

var readonlyReflectMethods = map[string]bool{
	"has":                      true,
	"ownKeys":                  true,
	"getPrototypeOf":           true,
	"isExtensible":             true,
	"getOwnPropertyDescriptor": true,
}

// skipOuterExpressions is ts.skipOuterExpressions(node).
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// isSlot reports whether `slot` (an expression position such as `declaration.initializer`) holds `node`, ignoring
// the casts typescript-go synthesises from JSDoc, which TypeScript's tree does not have.
func isSlot(slot *ast.Node, node *ast.Node) bool {
	return tsx.Unreparse(slot) == tsx.Unreparse(node)
}

// argumentAt is call.arguments[index]; nil where TypeScript reads undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

// optionalKey is a `string | undefined` key as the declaresGetter and declaresSetter helpers take it.
func optionalKey(key string, hasKey bool) *string {
	if !hasKey {
		return nil
	}
	return &key
}

// nodeText is node.getText().
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

var packageTypeTestKey = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("R-rel-orm-pool.packageTypeTest")

// isPackageType is `context.isPackageType(expression, packages, typeNames)` of the performance rule context, with a
// nil typeNames for the omitted argument.
func isPackageType(context *rule.Context, expression *ast.Node, packages []string, typeNames []string) bool {
	test := packageTypeTestKey.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return test(expression, packages, typeNames)
}

// isBindingName is ts.isBindingName(node).
func isBindingName(node *ast.Node) bool {
	return node != nil && (node.Kind == ast.KindIdentifier || node.Kind == ast.KindObjectBindingPattern || node.Kind == ast.KindArrayBindingPattern)
}

// Primitive literals whose conversion to a number runs no user code.
func staticPrimitive(expression *ast.Node) bool {
	value := skipOuterExpressions(expression)
	return ast.IsNumericLiteral(value) ||
		ast.IsBigIntLiteral(value) ||
		ast.IsStringLiteralLike(value) ||
		ast.IsVoidExpression(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

// A computed key that names a known member of the global `Symbol` cannot be `length`.
func knownSymbolKey(name *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsComputedPropertyName(name) {
		return false
	}
	key := sharedmisc.UnwrapExpression(name.Expression())
	if !ast.IsPropertyAccessExpression(key) && !ast.IsElementAccessExpression(key) {
		return false
	}
	if _, hasMember := coresyntaxast.StaticMemberName(key); !hasMember {
		return false
	}
	return coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(key.Expression()), "Symbol", typeChecker)
}

// `Array.from` converts an array-like `length` to a number, which runs user code unless the literal
// stores a primitive there. A spread or dynamic key can add a coercible `length`; an array literal
// keeps its own safe length.
func preservesArrayLikeLength(object *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsObjectLiteralExpression(object) {
		return true
	}
	properties := object.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsSpreadAssignment(property) {
			return false
		}
		key, hasKey := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if hasKey && key == "length" {
			return ast.IsPropertyAssignment(property) && staticPrimitive(property.Initializer())
		}
		if !hasKey && (property.Name() == nil || !knownSymbolKey(property.Name(), typeChecker)) {
			return false
		}
	}
	return true
}

// `Object.defineProperty`'s descriptor can install a getter or setter, or hide one behind a spread or a
// dynamic key, so a later read or write of that key can run code that rewrites the tracked object.
func installsAccessor(call *ast.Node) bool {
	var descriptor *ast.Node
	if argument := argumentAt(call, 2); argument != nil {
		descriptor = skipOuterExpressions(argument)
	}
	if descriptor == nil || !ast.IsObjectLiteralExpression(descriptor) {
		return true
	}
	for _, property := range descriptor.Properties() {
		if ast.IsGetAccessorDeclaration(property) || ast.IsSetAccessorDeclaration(property) {
			return true
		}
		if ast.IsSpreadAssignment(property) {
			return true
		}
		var key string
		var hasKey bool
		if ast.IsShorthandPropertyAssignment(property) {
			key, hasKey = property.Name().Text(), true
		} else {
			key, hasKey = coresyntaxast.StaticPropertyName(property.Name(), nil)
		}
		if !hasKey || key == "get" || key == "set" {
			return true
		}
	}
	return false
}

// A value placed in an aggregate, object spread, return or property assignment can be read or mutated
// by code outside the rule's view; an object spread also runs the literal's getters.
func isAggregateEscape(parent *ast.Node, value *ast.Node, object *ast.Node) bool {
	if ast.IsShorthandPropertyAssignment(parent) {
		return isSlot(parent.Name(), value)
	}
	if ast.IsPropertyAssignment(parent) {
		return isSlot(parent.Initializer(), value)
	}
	if ast.IsArrayLiteralExpression(parent) || ast.IsReturnStatement(parent) {
		return true
	}
	if ast.IsArrowFunction(parent) && isSlot(parent.Body(), value) {
		return true
	}
	if ast.IsSpreadAssignment(parent) {
		return isSlot(parent.Expression(), value) && coresyntaxast.DeclaresGetter(object, nil)
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		return binary.OperatorToken.Kind == ast.KindEqualsToken && isSlot(binary.Right, value)
	}
	return false
}

// A write inside a function body runs when that function is invoked, so a helper declared before the
// literal can still run before the read.
func writesBeforeRead(literal *ast.Node, readSite *ast.Node) func(write *ast.Node) bool {
	ordered := requestnode.OrderBeforeRequest(literal, readSite)
	return func(write *ast.Node) bool {
		return ordered(write) || tsx.FindAncestor(write, ast.IsFunctionLike) != tsx.FindAncestor(readSite, ast.IsFunctionLike)
	}
}

// A dynamic member name can be any declared getter, and reading it runs that getter's body.
func dynamicGetterRead(
	access *ast.Node,
	key *string,
	target *ast.Node,
	literal trackedLiteral,
	writesBefore func(write *ast.Node) bool,
) bool {
	return key == nil && !ast.IsAssignmentTarget(target) && coresyntaxast.DeclaresGetter(literal, nil) && writesBefore(access)
}

// `Array.from` reads own values, so a getter the read invokes can rewrite the selection, it runs the
// iterator the literal declares, it converts an array-like `length`, and it calls its mapping callback
// with `thisArg`, which may be the tracked object and rewrite it through `this`.
func preservesFrom(
	call *ast.Node,
	argument *ast.Node,
	method string,
	literal trackedLiteral,
	typeChecker *checker.Checker,
) bool {
	return method == "from" &&
		argumentAt(call, 2) != tsx.Unreparse(argument) &&
		!coresyntaxast.DeclaresGetter(literal, nil) &&
		!coresyntaxast.DeclaresIterator(literal, typeChecker) &&
		preservesArrayLikeLength(literal, typeChecker)
}

// One call that receives the tracked literal, with the parts that decide what it writes or reads.
type memberCall struct {
	call                 *ast.Node
	method               string
	argument             *ast.Node
	isFirstArg           bool
	selectedKey          string
	keyName              *string
	preservesSelectedKey bool
}

func preservesObjectCall(member memberCall, literal trackedLiteral) bool {
	if valueReadingObjectMethods[member.method] {
		return !coresyntaxast.DeclaresGetter(literal, nil)
	}
	if readonlyObjectMethods[member.method] {
		return true
	}
	if member.method == "assign" {
		return !member.isFirstArg && !coresyntaxast.DeclaresGetter(literal, nil)
	}
	if member.method != "defineProperty" {
		return false
	}
	// Reading the descriptor runs its getters, and an installed accessor runs on a later use of its key.
	if !member.isFirstArg {
		return !coresyntaxast.DeclaresGetter(literal, nil)
	}
	return member.preservesSelectedKey && !installsAccessor(member.call)
}

// `Reflect.set` writes through its first target or fourth receiver, running whichever setter exists.
func setWritesSelection(
	call *ast.Node,
	argument *ast.Node,
	keyName *string,
	selectedKey string,
	literal trackedLiteral,
) bool {
	writes := func(value *ast.Node) bool {
		return value == tsx.Unreparse(argument) &&
			(keyName == nil || *keyName == selectedKey || *keyName == "__proto__" || coresyntaxast.DeclaresSetter(literal, keyName))
	}
	return writes(argumentAt(call, 0)) || writes(argumentAt(call, 3))
}

func preservesReflectCall(member memberCall, literal trackedLiteral) bool {
	if readonlyReflectMethods[member.method] {
		return true
	}
	if member.method == "get" {
		return !coresyntaxast.DeclaresGetter(literal, nil)
	}
	if member.method == "set" {
		return !setWritesSelection(member.call, member.argument, member.keyName, member.selectedKey, literal)
	}
	return member.method == "deleteProperty" && member.preservesSelectedKey
}

func preservesProperty(
	call *ast.Node,
	argument *ast.Node,
	selectedKey string,
	typeChecker *checker.Checker,
	literal trackedLiteral,
) bool {
	if ast.IsNewExpression(call) {
		return false
	}
	callee := skipOuterExpressions(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	owner := skipOuterExpressions(callee.Expression())
	method, hasMethod := coresyntaxast.StaticMemberName(callee)
	if !hasMethod || method == "" {
		return false
	}
	isFirstArg := argumentAt(call, 0) == tsx.Unreparse(argument)
	var keyName *string
	if key := argumentAt(call, 1); key != nil {
		if key = skipOuterExpressions(key); ast.IsStringLiteralLike(key) {
			text := key.Text()
			keyName = &text
		}
	}
	preservesSelectedKey := !isFirstArg || (keyName != nil && *keyName != selectedKey && *keyName != "__proto__")
	member := memberCall{
		call:                 call,
		method:               method,
		argument:             argument,
		isFirstArg:           isFirstArg,
		selectedKey:          selectedKey,
		keyName:              keyName,
		preservesSelectedKey: preservesSelectedKey,
	}
	if coresyntaxast.IsUnshadowedGlobal(owner, "Object", typeChecker) {
		return preservesObjectCall(member, literal)
	}
	if coresyntaxast.IsUnshadowedGlobal(owner, "Reflect", typeChecker) {
		return preservesReflectCall(member, literal)
	}
	if coresyntaxast.IsUnshadowedGlobal(owner, "Array", typeChecker) {
		return method == "isArray" || method == "of" || preservesFrom(call, argument, method, literal, typeChecker)
	}
	return false
}

// Whether a member name is the selected property, `__proto__`, the selected array index or its length.
func matchesSelectedKey(
	literal trackedLiteral,
	expectedKey string,
	key *string,
	depth int,
) bool {
	return key == nil ||
		*key == expectedKey ||
		*key == "__proto__" ||
		(*key == "length" && (depth > 0 || ast.IsArrayLiteralExpression(literal)))
}

// The small use shapes the write-tracking walk tests: a member read or write, a call receiving the
// value, a destructuring initializer and an assignment or `delete` target.
func isMemberAccessOf(node *ast.Node, value *ast.Node) bool {
	return node != nil &&
		(ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) &&
		isSlot(node.Expression(), value)
}

func isCallOf(node *ast.Node, value *ast.Node) bool {
	return node != nil && ast.IsCallExpression(node) && isSlot(node.Expression(), value)
}

func isCallArgumentOf(node *ast.Node, value *ast.Node) bool {
	return node != nil &&
		(ast.IsCallExpression(node) || ast.IsNewExpression(node)) &&
		!isSlot(node.Expression(), value)
}

func isBindingOf(node *ast.Node, value *ast.Node) bool {
	return node != nil &&
		ast.IsVariableDeclaration(node) &&
		node.Initializer() != nil && isSlot(node.Initializer(), value) &&
		isBindingName(node.Name())
}

func isAssignmentOrDelete(target *ast.Node, nextParent *ast.Node) bool {
	return ast.IsAssignmentTarget(target) || ast.IsDeleteExpression(nextParent)
}

// Another module can import and mutate an exported binding, so its value is not provably constant.
func exportedBinding(declaration *ast.Node) bool {
	statement := tsx.FindAncestor(declaration, ast.IsVariableStatement)
	if statement == nil {
		return false
	}
	modifiers := statement.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}
