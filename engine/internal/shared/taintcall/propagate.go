// Calls that carry taint from an input to their result (design section 2.3). Any call not listed
// here, and not a project-local function with a return summary, returns a clean value:
// under-tainting is the precision lever.
package taintcall

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// For a string receiver these operations return a string or split it into an array of strings.
var stringResultMethods = []string{
	"toString",
	"trim",
	"trimStart",
	"trimEnd",
	"toLowerCase",
	"toUpperCase",
	"toLocaleLowerCase",
	"toLocaleUpperCase",
	"normalize",
	"charAt",
	"repeat",
	"slice",
	"substring",
	"substr",
	"split",
	"replace",
	"replaceAll",
	"padStart",
	"padEnd",
}

// `value.trim()`: the result carries the receiver's taint.
var receiverMethods = membershipOf(append(append([]string{}, stringResultMethods...),
	"valueOf",
	"join",
	"concat",
	"map",
	"filter",
	"find",
	"findLast",
	"toReversed",
	"toSpliced",
	"sort",
	"reverse",
	"match",
	"matchAll",
	"at",
	"flat",
	"flatMap",
	"splice",
	"toSorted",
	"with",
	"shift",
	"pop",
))
var stringResultMethodNames = membershipOf(stringResultMethods)

func membershipOf(names []string) map[string]bool {
	members := make(map[string]bool, len(names))
	for _, name := range names {
		members[name] = true
	}
	return members
}

// Global functions whose result carries their first argument's taint. `String` is a sanitizer for
// NoSQL filters.
var globalFunctions = map[string]model.PropagationSource{
	"String":             model.PropagationSourceFirst,
	"decodeURI":          model.PropagationSourceFirst,
	"decodeURIComponent": model.PropagationSourceFirst,
	"encodeURI":          model.PropagationSourceFirst,
	"encodeURIComponent": model.PropagationSourceFirst,
	"atob":               model.PropagationSourceFirst,
	"btoa":               model.PropagationSourceFirst,
	"escape":             model.PropagationSourceFirst,
	"unescape":           model.PropagationSourceFirst,
	"structuredClone":    model.PropagationSourceKeep,
}

// Functions whose result can hold characters their input does not. `from` is `Buffer.from(text, 'base64')`.
var decoders = membershipOf([]string{"decodeURI", "decodeURIComponent", "atob", "unescape", "from", "parse"})

// Module or global namespaces: exported function -> 'first' (argument 0), 'any' (any argument), or
// 'keep' (argument 0 with its `whole` flag kept, for copies of the whole object).
var namespaceFunctions = map[string]map[string]model.PropagationSource{
	// Parsing a whole body yields a whole object, which a Mongo filter can take as operators.
	"globalThis": {"structuredClone": model.PropagationSourceKeep},
	"JSON":       {"parse": model.PropagationSourceKeep, "stringify": model.PropagationSourceFirst},
	"Buffer":     {"from": model.PropagationSourceFirst, "concat": model.PropagationSourceFirst},
	"Promise": {
		"resolve":    model.PropagationSourceKeep,
		"all":        model.PropagationSourceFirst,
		"allSettled": model.PropagationSourceFirst,
		"race":       model.PropagationSourceFirst,
		"any":        model.PropagationSourceFirst,
	},
	"Array": {"from": model.PropagationSourceFirst},
	"Object": {
		"assign":      model.PropagationSourceKeepAny,
		"freeze":      model.PropagationSourceKeep,
		"seal":        model.PropagationSourceKeep,
		"fromEntries": model.PropagationSourceFirst,
		"entries":     model.PropagationSourceFirst,
		"keys":        model.PropagationSourceFirst,
		"values":      model.PropagationSourceFirst,
	},
	// `use(params)` in a client component is `await params` in a server one.
	"react":       {"use": model.PropagationSourceKeep},
	"path":        {"join": model.PropagationSourceAny, "resolve": model.PropagationSourceAny, "normalize": model.PropagationSourceFirst},
	"url":         {"parse": model.PropagationSourceFirst, "resolve": model.PropagationSourceAny},
	"querystring": {"parse": model.PropagationSourceKeep},
	"qs":          {"parse": model.PropagationSourceKeep},
	"yaml":        {"parse": model.PropagationSourceKeep},
	"lodash": {
		"get":       model.PropagationSourceFirst,
		"pick":      model.PropagationSourceFirst,
		"omit":      model.PropagationSourceKeep,
		"clone":     model.PropagationSourceKeep,
		"cloneDeep": model.PropagationSourceKeep,
	},
}
var globalNamespaces = membershipOf([]string{"JSON", "Buffer", "Object", "Promise", "Array", "globalThis"})

// skipOuterExpressions is ts.skipOuterExpressions(node) with its default kinds; nil stays nil.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(tsx.Unreparse(node), ast.OEKAll)
}

var argumentsWord = jsre.MustCompile(`\barguments\b`, "")

// `ids.map(() => '?')` or `ids.map((_, i) => '$' + (i + 1))`: the result is built without reading
// the element. The third parameter is the whole array, so reading it reads the elements too. Any
// identifier with such a name counts as a read, shadowed or not, so the answer errs towards
// propagating.
func ignoresElement(callback *ast.Node) bool {
	fn := skipOuterExpressions(callback)
	if fn == nil || !(ast.IsArrowFunction(fn) || ast.IsFunctionExpression(fn)) {
		return false
	}
	parameters := tsx.Parameters(fn)
	var element, array *ast.Node
	if len(parameters) > 0 {
		element = parameters[0]
	}
	if len(parameters) > 2 {
		array = parameters[2]
	}
	sourceFile := ast.GetSourceFileOfNode(fn)
	if ast.IsFunctionExpression(fn) && argumentsWord.Test(tsx.Text(sourceFile, fn.Body())) {
		return false
	}
	if element == nil {
		return true
	}
	elementNames := []*ast.Node{element}
	if array != nil {
		elementNames = append(elementNames, array)
	}
	names := map[string]bool{}
	for _, parameter := range elementNames {
		if !ast.IsIdentifier(parameter.Name()) {
			return false
		}
	}
	for _, parameter := range elementNames {
		names[tsx.Text(sourceFile, parameter.Name())] = true
	}
	var reads func(node *ast.Node) bool
	reads = func(node *ast.Node) bool {
		return (ast.IsIdentifier(node) && names[node.Text()]) || tsx.ForEachChildUntil(node, reads)
	}
	return !reads(fn.Body())
}

var numberChecks = membershipOf([]string{"isInteger", "isSafeInteger", "isFinite"})

func callbackFunction(callback *ast.Node) *ast.Node {
	fn := skipOuterExpressions(callback)
	if fn != nil && (ast.IsArrowFunction(fn) || ast.IsFunctionExpression(fn)) {
		return fn
	}
	return nil
}

// The one expression a callback returns: its expression body or its lone `return`.
func returnedExpression(fn *ast.Node) *ast.Node {
	body := fn.Body()
	if !ast.IsBlock(body) {
		return skipOuterExpressions(body)
	}
	statements := tsx.Statements(body)
	if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
		return nil
	}
	return skipOuterExpressions(statements[0].Expression())
}

// `ids.map(Number)` or `ids.map((id) => parseInt(id, 10))`: every element becomes a number.
func mapsToNumbers(callback *ast.Node, typeChecker *checker.Checker) bool {
	if callback == nil {
		return false
	}
	if taintpath.IsNumericFunction(callback, typeChecker) {
		return true
	}
	fn := callbackFunction(callback)
	var returned *ast.Node
	if fn != nil {
		returned = returnedExpression(fn)
	}
	return returned != nil && ast.IsCallExpression(returned) && taintpath.IsNumericCall(returned, typeChecker)
}

func isNumberCheck(expression *ast.Node, typeChecker *checker.Checker) bool {
	callee := skipOuterExpressions(expression)
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	return ast.IsIdentifier(receiver) &&
		receiver.Text() == "Number" &&
		numberChecks[callee.Name().Text()] &&
		taintpath.IsBuiltinReference(receiver, typeChecker)
}

// `typeof element === 'number'` in either operand order.
func isNumberTypeof(value *ast.Node, isElement func(node *ast.Node) bool) bool {
	if !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator != ast.KindEqualsEqualsEqualsToken && operator != ast.KindEqualsEqualsToken {
		return false
	}
	for _, pair := range [2][2]*ast.Node{{binary.Left, binary.Right}, {binary.Right, binary.Left}} {
		typeOf := skipOuterExpressions(pair[0])
		result := skipOuterExpressions(pair[1])
		if ast.IsTypeOfExpression(typeOf) &&
			isElement(typeOf.Expression()) &&
			ast.IsStringLiteralLike(result) &&
			result.Text() == "number" {
			return true
		}
	}
	return false
}

// `ids.filter(Number.isInteger)` or `ids.filter((id) => typeof id === 'number')`: only numbers
// remain.
func keepsOnlyNumbers(callback *ast.Node, typeChecker *checker.Checker) bool {
	if callback == nil {
		return false
	}
	if isNumberCheck(callback, typeChecker) {
		return true
	}
	fn := callbackFunction(callback)
	if fn == nil || (ast.IsFunctionExpression(fn) && fn.AsFunctionExpression().AsteriskToken != nil) ||
		ast.HasSyntacticModifier(fn, ast.ModifierFlagsAsync) {
		return false
	}
	var element *ast.Node
	if parameters := tsx.Parameters(fn); len(parameters) > 0 {
		element = parameters[0].Name()
	}
	returned := returnedExpression(fn)
	if element == nil || !ast.IsIdentifier(element) || returned == nil {
		return false
	}
	elementSymbol := typeChecker.GetSymbolAtLocation(element)
	isElement := func(node *ast.Node) bool {
		value := skipOuterExpressions(node)
		return ast.IsIdentifier(value) && elementSymbol != nil && typeChecker.GetSymbolAtLocation(value) == elementSymbol
	}
	if ast.IsCallExpression(returned) {
		arguments := tsx.Arguments(returned)
		return len(arguments) == 1 && isElement(arguments[0]) && isNumberCheck(returned.Expression(), typeChecker)
	}
	return isNumberTypeof(returned, isElement)
}

// OwnLookup is an own-property lookup so inherited Object.prototype members (e.g. toString) never act as propagators.
// A nil record is the TypeScript undefined record; ok is false for undefined.
func OwnLookup[T any](record map[string]T, key string) (value T, ok bool) {
	value, ok = record[key]
	return value, ok
}

var builtinStringOwners = membershipOf([]string{"String"})
var builtinRegexOwners = membershipOf([]string{"RegExp"})
var builtinConcatOwners = membershipOf([]string{"String", "Array", "ReadonlyArray"})

func isBuiltinReceiverMethod(callee *ast.Node, owners map[string]bool, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(callee.Name())
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		owner := tsx.Parent(declaration)
		if !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) ||
			!ast.IsInterfaceDeclaration(owner) ||
			!owners[owner.Name().Text()] {
			return false
		}
	}
	return true
}

func argumentSourcesOf(callee *ast.Node, method string, typeChecker *checker.Checker) *model.ArgumentSources {
	if method == "concat" {
		if isBuiltinReceiverMethod(callee, builtinConcatOwners, typeChecker) {
			return &model.ArgumentSources{All: true}
		}
		return nil
	}
	if method == "with" && isBuiltinReceiverMethod(callee, builtinConcatOwners, typeChecker) {
		return &model.ArgumentSources{Index: 1}
	}
	if method == "replace" || method == "replaceAll" {
		if isBuiltinReceiverMethod(callee, builtinStringOwners, typeChecker) {
			return &model.ArgumentSources{Index: 1}
		}
		return nil
	}
	return nil
}

// A direct call of a global function or of a function imported from a listed module.
func functionPropagation(callee *ast.Node, typeChecker *checker.Checker) *model.Propagation {
	if from, listed := globalFunctions[callee.Text()]; listed && coresyntaxast.IsGlobalIdentifier(callee, typeChecker) {
		name := callee.Text()
		return &model.Propagation{From: from, Name: &name}
	}
	binding := securitybindings.ImportedFrom(callee, typeChecker)
	if binding == nil || binding.Exported == nil {
		return nil
	}
	functions, _ := OwnLookup(namespaceFunctions, binding.Module)
	mode, listed := OwnLookup(functions, *binding.Exported)
	if !listed || mode == "" {
		return nil
	}
	exported := *binding.Exported
	return &model.Propagation{From: mode, Name: &exported}
}

// Propagation returns how a call propagates: { from: 'receiver' } or { from: 'first' | 'any' | 'keep' | 'keep-any',
// name }, or nil when it does not.
func Propagation(call *ast.Node, typeChecker *checker.Checker) *model.Propagation {
	callee := skipOuterExpressions(call.Expression())
	if ast.IsIdentifier(callee) {
		return functionPropagation(callee, typeChecker)
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	receiver := skipOuterExpressions(callee.Expression())
	if method == "exec" &&
		(ast.IsRegularExpressionLiteral(receiver) || isBuiltinReceiverMethod(callee, builtinRegexOwners, typeChecker)) {
		return namedPropagation(model.PropagationSourceFirst, method)
	}
	if ast.IsPropertyAccessExpression(receiver) && (receiver.Name().Text() == "posix" || receiver.Name().Text() == "win32") {
		owner := securitybindings.ImportedFrom(receiver.Expression(), typeChecker)
		if owner != nil && owner.Module == "path" && owner.Exported != nil && (*owner.Exported == "*" || *owner.Exported == "default") {
			if mode, listed := OwnLookup(namespaceFunctions["path"], method); listed && mode != "" {
				return namedPropagation(mode, method)
			}
		}
	}
	if ast.IsIdentifier(receiver) {
		binding := securitybindings.ImportedFrom(receiver, typeChecker)
		namespace := ""
		if binding != nil {
			if binding.Exported != nil && (*binding.Exported == "*" || *binding.Exported == "default") {
				namespace = binding.Module
			}
		} else if globalNamespaces[receiver.Text()] && coresyntaxast.IsGlobalIdentifier(receiver, typeChecker) {
			namespace = receiver.Text()
		}
		if functions, found := OwnLookup(namespaceFunctions, namespace); namespace != "" && found {
			mode, listed := OwnLookup(functions, method)
			if !listed || mode == "" {
				return nil
			}
			return namedPropagation(mode, method)
		}
	}
	return receiverPropagation(call, callee, typeChecker)
}

func namedPropagation(from model.PropagationSource, name string) *model.Propagation {
	return &model.Propagation{From: from, Name: &name}
}

func receiverPropagation(call *ast.Node, callee *ast.Node, typeChecker *checker.Checker) *model.Propagation {
	method := callee.Name().Text()
	var callback *ast.Node
	if arguments := tsx.Arguments(call); len(arguments) > 0 {
		callback = arguments[0]
	}
	if (method == "map" || method == "flatMap") && (ignoresElement(callback) || mapsToNumbers(callback, typeChecker)) {
		return nil
	}
	if method == "filter" && keepsOnlyNumbers(callback, typeChecker) {
		return nil
	}
	if !receiverMethods[method] {
		return nil
	}
	argumentSources := argumentSourcesOf(callee, method, typeChecker)
	stringResult := (stringResultMethodNames[method] || (method == "concat" && argumentSources != nil && argumentSources.All)) &&
		((method != "slice" && method != "concat" && method != "split" &&
			taintpath.CouldBeString(callee.Expression(), typeChecker)) ||
			isBuiltinReceiverMethod(callee, builtinStringOwners, typeChecker))
	return &model.Propagation{
		From:            model.PropagationSourceReceiver,
		Name:            &method,
		StringResult:    &stringResult,
		ArgumentSources: argumentSources,
	}
}
