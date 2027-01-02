package collections

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Never mutated after initialisation.
var arrayCallbacks = jskit.NewSet(
	"every",
	"filter",
	"find",
	"findIndex",
	"findLast",
	"findLastIndex",
	"flatMap",
	"forEach",
	"map",
	"reduce",
	"reduceRight",
	"some",
	"sort",
	"toSorted",
)
var arrayInterfaces = jskit.NewSet("Array", "ReadonlyArray")
var arrayFromSources = jskit.NewSet("Array", "ReadonlyArray", "Set", "ReadonlySet")
var keyedInterfaces = jskit.NewSet("Map", "ReadonlyMap", "Set", "ReadonlySet")

// standardInterfaceCache is `standardInterfaceCache`: the checker keys the state, the call the inner map; "" stands for
// the cached null. The inner map belongs to the goroutine that analyses the checker's program.
var standardInterfaceCache = rule.NewKey[map[*ast.Node]string]("collections.standard-interface")

// repeatOwnerCache is `repeatOwnerCache`: nil stands for the cached null.
var repeatOwnerCache = rule.NewKey[map[*ast.Node]model.RepeatOwner]("collections.repeat-owner")

// StandardInterface returns the name of the default-library interface declaring the call's signature; ok is false
// for undefined.
func StandardInterface(call *ast.Node, typeChecker *checker.Checker) (name string, ok bool) {
	byCall := standardInterfaceCache.InChecker(typeChecker, func() map[*ast.Node]string { return map[*ast.Node]string{} })
	if cached, found := byCall[call]; found {
		return cached, cached != ""
	}
	result := directCallbackInterface(call, typeChecker)
	if result == "" {
		result = libraryInterface(typeChecker.GetResolvedSignature(call), typeChecker)
	}
	byCall[call] = result
	return result, result != ""
}

// For a single library signature, inferring a callback's return type cannot
// change the declaring interface. Ask for the member's type at this use site
// so shadowed methods, overrides and overloads still use full resolution.
func directCallbackInterface(call *ast.Node, typeChecker *checker.Checker) string {
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || len(call.Arguments()) == 0 {
		return ""
	}
	callee := call.Expression()
	if !ast.IsPropertyAccessExpression(callee) || !arrayCallbacks.Has(callee.Name().Text()) {
		return ""
	}
	callback := call.Arguments()[0]
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return ""
	}
	member := typeChecker.GetTypeAtLocation(callee)
	if member.Flags()&checker.TypeFlagsObject == 0 {
		return ""
	}
	signatures := typeChecker.GetCallSignatures(typeChecker.GetApparentType(member))
	if len(signatures) != 1 {
		return ""
	}
	return libraryInterface(signatures[0], typeChecker)
}

func libraryInterface(signature *checker.Signature, typeChecker *checker.Checker) string {
	if signature == nil || signature.Declaration() == nil {
		return ""
	}
	declaration := signature.Declaration()
	if owner := declaration.Parent; ast.IsInterfaceDeclaration(owner) && rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
		return owner.Name().Text()
	}
	return ""
}

func IsStandardArrayCall(call *ast.Node, typeChecker *checker.Checker) bool {
	owner, ok := StandardInterface(call, typeChecker)
	return ok && arrayInterfaces.Has(owner)
}

func IsStandardCallback(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := call.Expression()
	method := ""
	hasMethod := false
	if callee.Kind == ast.KindPropertyAccessExpression {
		method, hasMethod = callee.Name().Text(), true
	}
	if callee.Kind == ast.KindElementAccessExpression && ast.IsStringLiteralLike(callee.AsElementAccessExpression().ArgumentExpression) {
		method, hasMethod = callee.AsElementAccessExpression().ArgumentExpression.Text(), true
	}
	if !hasMethod || !arrayCallbacks.Has(method) {
		return false
	}

	// Method names alone would also match custom APIs that store the callback for later.
	owner, ok := StandardInterface(call, typeChecker)
	if !ok {
		return false
	}
	return arrayInterfaces.Has(owner) || (method == "forEach" && keyedInterfaces.Has(owner))
}

// IsArrayFromMapper recognizes the second argument of native Array.from.
// Generic array-like objects may only describe a constant length.
func IsArrayFromMapper(call, callback *ast.Node, typeChecker *checker.Checker) bool {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "from" {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 || tsx.Unreparse(arguments[1]) != tsx.Unreparse(callback) {
		return false
	}
	owner, ok := StandardInterface(call, typeChecker)
	if !ok || owner != "ArrayConstructor" || !NativeCollection(arguments[0], arrayFromSources, typeChecker) {
		return false
	}
	source := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	if ast.IsNewExpression(source) {
		input := tsx.Arguments(source)
		if len(input) == 0 || ArraySizeBound(input[0], typeChecker, 0, false) <= SmallLiteralLimit {
			return false
		}
	}
	return true
}

// CallbackCollection returns the input to a recognized iteration call.
func CallbackCollection(call *ast.Node) *ast.Node {
	callee := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "from" && len(tsx.Arguments(call)) > 1 {
		return tsx.Arguments(call)[0]
	}
	return callee.Expression()
}

// boundedLiteralSize returns ok false for undefined.
func boundedLiteralSize(expression *ast.Node) (size int, ok bool) {
	collection := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if collection.Kind != ast.KindArrayLiteralExpression {
		return 0, false
	}
	elements := collection.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) > 1 {
		return 0, false
	}
	for _, element := range elements {
		if element.Kind == ast.KindSpreadElement {
			return 0, false
		}
	}
	return len(elements), true
}

// loadwise-reviewed high-branch-complexity -- one ancestor walk where each branch decides continue, stop or report for one kind of repeating ancestor; splitting needs a continue/stop/owner tri-state that hides the single upward scan
func computeRepeatOwner(node *ast.Node, typeChecker *checker.Checker) model.RepeatOwner {
	child := node
	for parent := tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if parent.Kind == ast.KindForOfStatement || parent.Kind == ast.KindForInStatement {
			// Destructuring defaults on the left are evaluated for each binding.
			if child == tsx.Unreparse(parent.AsForInOrOfStatement().Expression) {
				continue
			}
			size, bounded := 0, false
			if parent.Kind == ast.KindForOfStatement {
				size, bounded = boundedLiteralSize(parent.AsForInOrOfStatement().Expression)
			}
			if bounded && size == 0 {
				return nil
			}
			if !bounded || size != 1 {
				return parent
			}
		} else if parent.Kind == ast.KindForStatement {
			if child != tsx.Unreparse(parent.AsForStatement().Initializer) {
				return parent
			}
		} else if parent.Kind == ast.KindWhileStatement || parent.Kind == ast.KindDoStatement {
			return parent
		} else if ast.IsFunctionLike(parent) {
			if (parent.Kind != ast.KindFunctionExpression && parent.Kind != ast.KindArrowFunction) || parent.BodyData().AsteriskToken != nil {
				return nil
			}
			expression := sharedmisc.OutermostExpression(parent)
			call := tsx.Parent(expression)
			if call.Kind != ast.KindCallExpression {
				return nil
			}
			if tsx.Unreparse(call.Expression()) == tsx.Unreparse(expression) {
				continue
			}
			arguments := tsx.Arguments(call)
			firstArgument := len(arguments) > 0 && tsx.Unreparse(arguments[0]) == tsx.Unreparse(expression)
			if !(firstArgument && IsStandardCallback(call, typeChecker)) && !IsArrayFromMapper(call, expression, typeChecker) {
				return nil
			}
			callee := call.Expression()
			if callee.Kind != ast.KindPropertyAccessExpression && callee.Kind != ast.KindElementAccessExpression {
				return nil
			}
			size, bounded := boundedLiteralSize(CallbackCollection(call))
			if bounded && size == 0 {
				return nil
			}
			if !bounded || size != 1 {
				return parent
			}
		} else if parent.Kind == ast.KindPropertyDeclaration && child == tsx.Unreparse(parent.AsPropertyDeclaration().Initializer) {
			// Instance fields run on construction, potentially long after the surrounding loop.
			if ast.GetCombinedModifierFlags(parent)&ast.ModifierFlagsStatic == 0 {
				return nil
			}
		}
	}
	return nil
}

// FindRepeatOwner returns nil when nothing repeats the node.
func FindRepeatOwner(node *ast.Node, typeChecker *checker.Checker) model.RepeatOwner {
	byNode := repeatOwnerCache.InChecker(typeChecker, func() map[*ast.Node]model.RepeatOwner { return map[*ast.Node]model.RepeatOwner{} })
	if cached, found := byNode[node]; found {
		return cached
	}
	owner := computeRepeatOwner(node, typeChecker)
	byNode[node] = owner
	return owner
}

func IsRepeated(node *ast.Node, typeChecker *checker.Checker) bool {
	return FindRepeatOwner(node, typeChecker) != nil
}

var iteratingMethods = jskit.NewSet("map", "forEach", "flatMap", "reduce", "filter", "some", "every", "find")

const UNTYPED_COLLECTION_REASON = "The iterated collection is untyped, so its size is unknown. Review whether it can grow large."

// A callback passed to `.map`/`.forEach` on a receiver of type `any` is not recognised as an array
// iteration, so its queries would never count as per-item. The callback is still the repeating
// scope, at lower precision. Returns an ArrowFunction, FunctionExpression or MethodDeclaration node, or nil.
func UntypedIterationCallback(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callback := tsx.FindAncestor(call, ast.IsFunctionLike)
	if callback == nil ||
		(callback.Kind != ast.KindArrowFunction && callback.Kind != ast.KindFunctionExpression && callback.Kind != ast.KindMethodDeclaration) ||
		callback.BodyData().AsteriskToken != nil {
		return nil
	}
	argument := callback
	for ast.IsOuterExpression(tsx.Parent(argument), ast.OEKAll) && tsx.Unreparse(tsx.Parent(argument).Expression()) == argument {
		argument = tsx.Parent(argument)
	}
	iteration := tsx.Parent(argument)
	if iteration.Kind != ast.KindCallExpression {
		return nil
	}
	arguments := tsx.Arguments(iteration)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]) != tsx.Unreparse(argument) ||
		iteration.Expression().Kind != ast.KindPropertyAccessExpression ||
		!iteratingMethods.Has(iteration.Expression().Name().Text()) {
		return nil
	}
	receiverType := typeChecker.GetTypeAtLocation(iteration.Expression().Expression())
	if receiverType.Flags()&checker.TypeFlagsAny != 0 {
		return callback
	}
	return nil
}

var promiseCombinators = jskit.NewSet("all", "allSettled", "any", "race")
var mappingMethods = jskit.NewSet("map", "flatMap", "from")

// combinatorName returns ok false for undefined.
func combinatorName(call *ast.Node, argument *ast.Node) (name string, ok bool) {
	if call.Kind != ast.KindCallExpression {
		return "", false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]) != tsx.Unreparse(argument) {
		return "", false
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if callee.Kind == ast.KindPropertyAccessExpression &&
		callee.Expression().Kind == ast.KindIdentifier &&
		callee.Expression().Text() == "Promise" &&
		promiseCombinators.Has(callee.Name().Text()) {
		return callee.Name().Text(), true
	}
	return "", false
}

// `Promise.all(items.map(async (item) => ...))`, directly or through `const pending =
// items.map(...)`: the callbacks start together, so their awaits overlap instead of running one
// after another. ok is false for undefined; owner may be nil.
func PromiseCombinatorOf(owner *ast.Node, typeChecker *checker.Checker) (name string, ok bool) {
	if owner == nil || (owner.Kind != ast.KindArrowFunction && owner.Kind != ast.KindFunctionExpression) {
		return "", false
	}
	iteration := tsx.Parent(sharedmisc.OutermostExpression(owner))
	if iteration.Kind != ast.KindCallExpression ||
		iteration.Expression().Kind != ast.KindPropertyAccessExpression ||
		!mappingMethods.Has(iteration.Expression().Name().Text()) {
		return "", false
	}
	mapped := sharedmisc.OutermostExpression(iteration)
	if tsx.Parent(mapped).Kind == ast.KindAwaitExpression {
		return "", false
	}
	if direct, found := combinatorName(tsx.Parent(mapped), mapped); found {
		return direct, true
	}
	declaration := tsx.Parent(mapped)
	if declaration.Kind != ast.KindVariableDeclaration ||
		tsx.Unreparse(declaration.Initializer()) != tsx.Unreparse(mapped) ||
		declaration.Name().Kind != ast.KindIdentifier {
		return "", false
	}
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return node.Kind == ast.KindBlock || node.Kind == ast.KindSourceFile
	})
	if scope == nil {
		return "", false
	}
	variableName := declaration.Name()
	symbol := typeChecker.GetSymbolAtLocation(variableName)
	if symbol == nil {
		return "", false
	}
	found := ""
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found != "" {
			return
		}
		if node.Kind == ast.KindIdentifier &&
			node.Text() == variableName.Text() &&
			node != variableName &&
			typeChecker.GetSymbolAtLocation(node) == symbol {
			mapped = sharedmisc.OutermostExpression(node)
			found, _ = combinatorName(tsx.Parent(mapped), mapped)
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return found, found != ""
}

// ElementBinding returns the BindingName node, or nil.
func ElementBinding(owner *ast.Node) *ast.Node {
	if owner.Kind == ast.KindForOfStatement && owner.AsForInOrOfStatement().Initializer.Kind == ast.KindVariableDeclarationList {
		declarations := owner.AsForInOrOfStatement().Initializer.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 0 {
			return nil
		}
		return declarations[0].Name()
	}
	if ast.IsFunctionLike(owner) {
		parameters := tsx.Parameters(owner)
		if len(parameters) == 0 {
			return nil
		}
		return parameters[0].Name()
	}
	return nil
}
