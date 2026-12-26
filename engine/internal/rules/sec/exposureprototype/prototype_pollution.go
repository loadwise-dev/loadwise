// prototype-pollution: request-controlled keys written into an object without filtering.
package exposureprototype

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposuremass"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// PrototypePollutionNamespace holds the prototype pollution checks. Every file of this package has its own table, so
// the name carries the file stem. Registered in register.go.
var PrototypePollutionNamespace model.SecurityCheckModule

const prototypePollutionRuleId = "prototype-pollution"
const prototypePollutionMessage = "Keys from `<source>` are written into an object without filtering, so `__proto__` or `constructor` can change the prototype of every object. Reject those keys, or copy only known fields."
const singleKeyReason = "Sets one own key; pollution needs a nested write."
const parameterPathReason = "Contextual: the key path is a function parameter; confirm callers never pass request-controlled keys."

var deepMergeFunctions = map[string]bool{"merge": true, "mergeWith": true, "defaultsDeep": true}
var pathWriteFunctions = map[string]bool{"set": true, "setWith": true, "update": true, "updateWith": true, "setProperty": true}
var pathLibraries = jsre.MustCompile(`^(?:lodash(?:-es)?(?:\/.*)?|object-path|dot-prop)$`, "")
var prototypeKeys = []string{"__proto__", "constructor", "prototype"}
var pollutingKeys = []string{"__proto__", "constructor"}

func libraryMethod(name string) bool {
	return deepMergeFunctions[name] || pathWriteFunctions[name]
}

func reportMessage(label string) string {
	return strings.Replace(prototypePollutionMessage, "<source>", label, 1)
}

func isNullPrototypeRoot(expression *ast.Node, typeChecker *checker.Checker) bool {
	name := unwrap(expression)
	var declaration *ast.Node
	if name != nil && ast.IsIdentifier(name) {
		if symbol := typeChecker.GetSymbolAtLocation(name); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return false
	}
	initializer := unwrap(declaration.Initializer())
	if initializer == nil {
		return false
	}
	if ast.IsNewExpression(initializer) {
		constructorName := nodeText(tsx.Unreparse(initializer.Expression()))
		return constructorName == "Map" || constructorName == "WeakMap"
	}
	if !ast.IsCallExpression(initializer) || nodeText(tsx.Unreparse(initializer.Expression())) != "Object.create" {
		return false
	}
	arguments := tsx.Arguments(initializer)
	return len(arguments) >= 1 && unwrap(arguments[0]).Kind == ast.KindNullKeyword
}

// The string literals of `['a', 'b'].includes(key)`, or of `BLOCKED.has(key)` where `BLOCKED` is a
// const `new Set([...literals])` that is never added to. ok is false where the TS returns undefined.
func literalKeyList(receiver *ast.Node, method string, typeChecker *checker.Checker) (keys []string, ok bool) {
	list := unwrap(receiver)
	if method == "has" {
		var declaration *ast.Node
		if ast.IsIdentifier(list) {
			if symbol := typeChecker.GetSymbolAtLocation(list); symbol != nil {
				declaration = symbol.ValueDeclaration
			}
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
			return nil, false
		}
		created := unwrap(declaration.Initializer())
		if created == nil || !ast.IsNewExpression(created) || nodeText(tsx.Unreparse(created.Expression())) != "Set" {
			return nil, false
		}
		if isSetMutated(declaration, typeChecker) {
			return nil, false
		}
		list = nil
		if first := astkit.Argument(created, 0); first != nil {
			list = unwrap(first)
		}
	}
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil, false
	}
	elements := list.Elements()
	keys = []string{}
	for _, element := range elements {
		if !ast.IsStringLiteralLike(element) {
			return nil, false
		}
		keys = append(keys, element.Text())
	}
	return keys, true
}

// setMutationCache is the WeakMap of the same name: declaration -> whether the Set it holds may be mutated.
var setMutationCache = rule.NewKey[map[*ast.Node]bool](unitID + ".setMutation")

func prototypePollutionIsExported(declaration *ast.Node) bool {
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || statement.Modifiers() == nil {
		return false
	}
	for _, modifier := range statement.Modifiers().Nodes {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

// `BLOCKED.has(key)` and `BLOCKED.size` read the set; any other reference (an alias, a computed
// method, an argument, an export) could reach `add` or `delete`.
func isSetRead(reference *ast.Node) bool {
	access := tsx.Parent(reference)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != reference {
		return false
	}
	if access.Name().Text() == "size" {
		return !ast.IsAssignmentTarget(access)
	}
	if access.Name().Text() != "has" {
		return false
	}
	parent := tsx.Parent(access)
	return ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == access
}

func isSetMutated(declaration *ast.Node, typeChecker *checker.Checker) bool {
	cache := setMutationCache.InChecker(typeChecker, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	if cached, known := cache[declaration]; known {
		return cached
	}
	symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node != declaration.Name() &&
			typeChecker.GetSymbolAtLocation(node) == symbol && !isSetRead(node) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	mutated := prototypePollutionIsExported(declaration) || visit(ast.GetSourceFileOfNode(declaration).AsNode())
	cache[declaration] = mutated
	return mutated
}

// Global pollution needs `__proto__`, or `constructor` followed by `prototype`. A `prototype` key
// on a plain object reaches no shared object; on a function it reaches the prototype of its
// instances, so it must be excluded only when the indexed object can be called.
func requiredExclusions(indexed *ast.Node, typeChecker *checker.Checker) []string {
	if indexed == nil {
		return pollutingKeys
	}
	indexedType := typeChecker.GetTypeAtLocation(indexed)
	members := []*checker.Type{indexedType}
	if indexedType.IsUnion() && indexedType.Types() != nil {
		members = indexedType.Types()
	}
	for _, member := range members {
		if coresyntaxast.HasBitFlag(member.Flags(), checker.TypeFlagsAny) ||
			coresyntaxast.HasBitFlag(member.Flags(), checker.TypeFlagsUnknown) ||
			len(typeChecker.GetSignaturesOfType(member, checker.SignatureKindCall)) > 0 {
			return prototypeKeys
		}
	}
	return pollutingKeys
}

// Every sensitive name must be excluded on the control-flow path that reaches this use. indexed is nil where the TS
// omits it.
func hasPrototypeKeyGuard(key *ast.Node, use *ast.Node, typeChecker *checker.Checker, indexed *ast.Node) bool {
	binding := unwrap(key)
	if !ast.IsIdentifier(binding) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(binding)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	variable := declaration
	if ast.IsBindingElement(declaration) {
		variable = declaration.Parent.Parent
	}
	if !ast.IsVariableDeclaration(variable) {
		return false
	}
	scope := tsx.FindAncestor(use, ast.IsFunctionLike)
	if scope == nil {
		scope = ast.GetSourceFileOfNode(use).AsNode()
	}
	if variable.Parent.Flags&ast.NodeFlagsConst == 0 && taintpath.IsReassigned(scope, symbol, typeChecker, false, nil) {
		return false
	}
	for _, excluded := range requiredExclusions(indexed, typeChecker) {
		guarded := taintpath.IsGuardedByCondition(use, func(condition *ast.Node, truth bool) bool {
			if ast.IsCallExpression(condition) && ast.IsPropertyAccessExpression(tsx.Unreparse(condition.Expression())) {
				method := tsx.Unreparse(condition.Expression())
				methodName := method.Name().Text()
				arguments := tsx.Arguments(condition)
				if (methodName != "includes" && methodName != "has") || len(arguments) != 1 ||
					typeChecker.GetSymbolAtLocation(unwrap(arguments[0])) != symbol {
					return false
				}
				options, ok := literalKeyList(method.Expression(), methodName, typeChecker)
				if !ok {
					return false
				}
				contains := slices.Contains(options, excluded)
				if truth {
					return !contains
				}
				return contains
			}
			if !ast.IsBinaryExpression(condition) {
				return false
			}
			binary := condition.AsBinaryExpression()
			operator := binary.OperatorToken.Kind
			if operator != ast.KindEqualsEqualsEqualsToken && operator != ast.KindExclamationEqualsEqualsToken {
				return false
			}
			equal := truth == (operator == ast.KindEqualsEqualsEqualsToken)
			pairs := [2][2]*ast.Node{{binary.Left, binary.Right}, {binary.Right, binary.Left}}
			for _, pair := range pairs {
				subject, literal := pair[0], pair[1]
				value := unwrap(literal)
				if !ast.IsStringLiteralLike(value) || typeChecker.GetSymbolAtLocation(unwrap(subject)) != symbol {
					continue
				}
				if equal {
					return value.Text() != excluded
				}
				return value.Text() == excluded
			}
			return false
		})
		if !guarded {
			return false
		}
	}
	return true
}

const primitiveTypes = checker.TypeFlagsStringLike |
	checker.TypeFlagsNumberLike |
	checker.TypeFlagsBooleanLike |
	checker.TypeFlagsBigIntLike |
	checker.TypeFlagsUndefined |
	checker.TypeFlagsNull

// The `__proto__` setter ignores a primitive, and an own `constructor` key set to one reaches no
// other object.
func isPrimitiveValue(expression *ast.Node, typeChecker *checker.Checker) bool {
	valueType := typeChecker.GetTypeAtLocation(expression)
	members := []*checker.Type{valueType}
	if valueType.IsUnion() && valueType.Types() != nil {
		members = valueType.Types()
	}
	for _, member := range members {
		if member.Flags()&primitiveTypes == 0 {
			return false
		}
	}
	return true
}

func rootExpression(node *ast.Node) *ast.Node {
	current := unwrap(node)
	for current != nil && (ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current)) {
		current = unwrap(current.Expression())
	}
	return current
}

func elementArgument(access *ast.Node) *ast.Node {
	return tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)
}

func hasDynamicElementAccess(target *ast.Node) bool {
	for access := target; access != nil; access = unwrap(access.Expression()) {
		if !ast.IsElementAccessExpression(access) && !ast.IsPropertyAccessExpression(access) {
			return false
		}
		if ast.IsElementAccessExpression(access) && !ast.IsStringLiteralLike(elementArgument(access)) {
			return true
		}
	}
	return false
}

func isSyntacticPrimitive(expression *ast.Node) bool {
	node := unwrap(expression)
	if ast.IsStringLiteralLike(node) ||
		ast.IsNumericLiteral(node) ||
		ast.IsNoSubstitutionTemplateLiteral(node) ||
		node.Kind == ast.KindTrueKeyword ||
		node.Kind == ast.KindFalseKeyword ||
		node.Kind == ast.KindNullKeyword {
		return true
	}
	if !ast.IsPrefixUnaryExpression(node) {
		return false
	}
	prefix := node.AsPrefixUnaryExpression()
	return (prefix.Operator == ast.KindPlusToken || prefix.Operator == ast.KindMinusToken) &&
		ast.IsNumericLiteral(unwrap(prefix.Operand))
}

// `target[key] = target[key] ?? {}`: for `__proto__` this stores the existing prototype back, for
// `constructor` an own copy of the inherited function, so the write reaches no other object. A
// nested write through the result is checked on its own.
func isDefaultingWrite(target *ast.Node, value *ast.Node) bool {
	fallback := unwrap(value)
	if !ast.IsBinaryExpression(fallback) {
		return false
	}
	binary := fallback.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if operator != ast.KindQuestionQuestionToken && operator != ast.KindBarBarToken {
		return false
	}
	empty := unwrap(binary.Right)
	isEmptyLiteral := (ast.IsObjectLiteralExpression(empty) && len(empty.Properties()) == 0) ||
		(ast.IsArrayLiteralExpression(empty) && len(empty.Elements()) == 0)
	return isEmptyLiteral && nodeText(unwrap(binary.Left)) == nodeText(target)
}

// `target[a][b] = value`, `target[a].x = value`: the first dynamic key may name `__proto__`.
func prototypePollutionCheckAssignment(node *ast.Node, context *model.SecurityRuleContext) {
	binary := node.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	target := unwrap(binary.Left)
	if !ast.IsElementAccessExpression(target) && !ast.IsPropertyAccessExpression(target) {
		return
	}
	if !hasDynamicElementAccess(target) {
		return
	}
	if isNullPrototypeRoot(rootExpression(target), context.Checker) {
		return
	}
	for access := unwrap(target.Expression()); access != nil; access = unwrap(access.Expression()) {
		if !ast.IsElementAccessExpression(access) && !ast.IsPropertyAccessExpression(access) {
			break
		}
		if !ast.IsElementAccessExpression(access) || ast.IsStringLiteralLike(elementArgument(access)) {
			continue
		}
		traced := context.Taint.Trace(elementArgument(access), model.SinkKindProtoKey, nil)
		if traced != nil && hasPrototypeKeyGuard(elementArgument(access), node, context.Checker, tsx.Unreparse(access.Expression())) {
			continue
		}
		if traced != nil {
			exposuremass.ReportTraced(context, model.TracedReport{Node: node, RuleID: prototypePollutionRuleId, Message: reportMessage(traced.Label), Trace: traced})
			return
		}
	}
	if !ast.IsElementAccessExpression(target) || ast.IsStringLiteralLike(elementArgument(target)) {
		return
	}
	right := tsx.Unreparse(binary.Right)
	if isSyntacticPrimitive(right) || isPrimitiveValue(right, context.Checker) {
		return
	}
	if isDefaultingWrite(target, right) {
		return
	}
	traced := context.Taint.Trace(elementArgument(target), model.SinkKindProtoKey, nil)
	if traced == nil {
		checkParameterPathWrite(node, context)
		return
	}
	if !hasPrototypeKeyGuard(elementArgument(target), node, context.Checker, tsx.Unreparse(target.Expression())) {
		context.Report(node, prototypePollutionRuleId, reportMessage(traced.Label), singleKeyReason, rule.NewObject().Set("taint", traced))
	}
}

func isParameterIdentifier(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(node) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsParameterDeclaration(declaration) {
			return true
		}
	}
	return false
}

func derivesFromParameter(expression *ast.Node, typeChecker *checker.Checker) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if isParameterIdentifier(node, typeChecker) {
			found = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(expression)
	return found
}

// `current = current[key]` inside the function that later writes `current[...]`: a nested path
// being walked.
func isWalkedPathVariable(expression *ast.Node, scope *ast.Node) bool {
	name := unwrap(expression)
	if name == nil || !ast.IsIdentifier(name) {
		return false
	}
	walked := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			left := tsx.Unreparse(binary.Left)
			if binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsIdentifier(left) && left.Text() == name.Text() {
				walkedFrom := unwrap(binary.Right)
				if !walked && ast.IsElementAccessExpression(walkedFrom) {
					receiver := unwrap(walkedFrom.Expression())
					walked = receiver != nil && nodeText(receiver) == name.Text()
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return walked
}

// Every pushed segment is written out and is not a prototype key.
func pushesOnlySafeKeys(push *ast.Node) bool {
	for _, argument := range astkit.Arguments(push) {
		if !ast.IsStringLiteralLike(argument) || slices.Contains(prototypeKeys, argument.Text()) {
			return false
		}
	}
	return true
}

// A guarded path array must be the one used at every step of the walk. Decline aliases,
// mutations and uses outside element reads, length checks and the membership tests themselves.
func protectedPathArray(index *ast.Node, scope *ast.Node, typeChecker *checker.Checker) bool {
	entry := unwrap(index)
	if !ast.IsElementAccessExpression(entry) || !ast.IsIdentifier(tsx.Unreparse(entry.Expression())) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(tsx.Unreparse(entry.Expression()))
	var parameter *ast.Node
	if symbol != nil {
		parameter = symbol.ValueDeclaration
	}
	if parameter == nil || !ast.IsParameterDeclaration(parameter) {
		return false
	}
	parameterType := tsx.DeclaredType(parameter)
	if parameterType == nil || !ast.IsArrayTypeNode(parameterType) || taintpath.IsReassigned(scope, symbol, typeChecker, true, nil) {
		return false
	}
	declaredName := parameter.Name()
	var unchecked func(node *ast.Node) bool
	unchecked = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node != declaredName && typeChecker.GetSymbolAtLocation(node) == symbol {
			access := tsx.Parent(node)
			isMemberOfNode := ast.IsPropertyAccessExpression(access) && tsx.Unreparse(access.Expression()) == node
			if isMemberOfNode {
				memberName := access.Name().Text()
				callParent := tsx.Parent(access)
				isCalled := ast.IsCallExpression(callParent) && tsx.Unreparse(callParent.Expression()) == access
				if memberName == "length" || (memberName == "includes" && isCalled) {
					return false
				}
				if memberName == "push" && isCalled && pushesOnlySafeKeys(callParent) {
					return false
				}
			}
			if !ast.IsElementAccessExpression(access) || tsx.Unreparse(access.Expression()) != node {
				return true
			}
			for _, key := range prototypeKeys {
				guarded := taintpath.IsGuardedByCondition(access, func(test *ast.Node, truth bool) bool {
					if truth || !ast.IsCallExpression(test) {
						return false
					}
					testArguments := tsx.Arguments(test)
					if len(testArguments) != 1 || !ast.IsPropertyAccessExpression(tsx.Unreparse(test.Expression())) {
						return false
					}
					argument := tsx.Unreparse(testArguments[0])
					testCallee := tsx.Unreparse(test.Expression())
					return testCallee.Name().Text() == "includes" &&
						typeChecker.GetSymbolAtLocation(testCallee.Expression()) == symbol &&
						ast.IsStringLiteralLike(argument) &&
						argument.Text() == key
				})
				if !guarded {
					return true
				}
			}
			return false
		}
		return tsx.ForEachChildUntil(node, unchecked)
	}
	return !unchecked(scope)
}

// minimist's setKey: a key path handed in by the caller is walked and written with no `__proto__`
// check. Whether the path is attacker-controlled depends on the callers, so this stays contextual.
func checkParameterPathWrite(node *ast.Node, context *model.SecurityRuleContext) {
	target := unwrap(node.AsBinaryExpression().Left)
	if !ast.IsElementAccessExpression(target) || ast.IsStringLiteralLike(elementArgument(target)) {
		return
	}
	scope := tsx.FindAncestor(node, ast.IsFunctionLike)
	if scope == nil {
		return
	}
	if !derivesFromParameter(elementArgument(target), context.Checker) {
		return
	}
	if !isWalkedPathVariable(target.Expression(), scope) || protectedPathArray(elementArgument(target), scope, context.Checker) {
		return
	}
	context.Report(node, prototypePollutionRuleId, reportMessage("the key path argument"), parameterPathReason, nil)
}

// prototypePollutionFunctionName returns ok false when the function has no name.
func prototypePollutionFunctionName(info *model.LibraryCall) (name string, ok bool) {
	if info.Method != nil && *info.Method != "" {
		return *info.Method, true
	}
	if info.Exported == nil || *info.Exported != "default" {
		if info.Exported == nil {
			return "", false
		}
		return *info.Exported, true
	}
	if info.Module == nil {
		return "", false
	}
	segments := strings.Split(*info.Module, "/")
	return segments[len(segments)-1], true
}

func sourceArguments(call *ast.Node, name string) []*ast.Node {
	arguments := astkit.Arguments(call)
	if name == "mergeWith" {
		if len(arguments) < 2 {
			return []*ast.Node{}
		}
		return arguments[1 : len(arguments)-1]
	}
	if len(arguments) < 1 {
		return []*ast.Node{}
	}
	return arguments[1:]
}

func wholeRequest(expression *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	traced := context.Taint.Trace(expression, model.SinkKindProtoKey, nil)
	if traced != nil && traced.Whole {
		return traced
	}
	return nil
}

func checkLibraryCall(call *ast.Node, context *model.SecurityRuleContext) {
	arguments := astkit.Arguments(call)
	if len(arguments) < 2 {
		return
	}
	callee := unwrap(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && !libraryMethod(callee.Name().Text()) {
		return
	}
	info := context.LibraryCall(call)
	if info == nil || info.Module == nil || *info.Module == "" || !pathLibraries.Test(*info.Module) || info.Tier == model.LibraryCallTierName {
		return
	}
	name, ok := prototypePollutionFunctionName(info)
	if !ok {
		return
	}
	libraryModule := *info.Module
	if deepMergeFunctions[name] {
		for _, argument := range sourceArguments(call, name) {
			traced := wholeRequest(argument, context)
			if traced != nil {
				exposuremass.ReportTraced(context, model.TracedReport{Node: argument, RuleID: prototypePollutionRuleId, Message: reportMessage(traced.Label), Trace: traced, ContextualReason: safeReleaseReason(libraryModule, context)})
				return
			}
		}
	} else if pathWriteFunctions[name] && len(arguments) >= 3 {
		if isNullPrototypeRoot(arguments[0], context.Checker) {
			return
		}
		traced := context.Taint.Trace(arguments[1], model.SinkKindProtoKey, nil)
		if traced != nil {
			exposuremass.ReportTraced(context, model.TracedReport{Node: arguments[1], RuleID: prototypePollutionRuleId, Message: reportMessage(traced.Label), Trace: traced, ContextualReason: safeReleaseReason(libraryModule, context)})
		}
	}
}

type localFunction struct {
	declaration *ast.Node
	body        *ast.Node
}

func localFunctionOf(call *ast.Node, typeChecker *checker.Checker) *localFunction {
	callee := unwrap(call.Expression())
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) {
		return &localFunction{declaration: declaration, body: declaration}
	}
	if !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	initializer := unwrap(declaration.Initializer())
	if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
		return &localFunction{declaration: declaration, body: initializer}
	}
	return nil
}

func hasUnguardedMergeStep(loop *ast.Node, key *ast.Node, local *localFunction, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(key)
	if symbol == nil {
		return false
	}
	writesKey, callsMerge, unguarded := false, false, false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		writes := false
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			left := tsx.Unreparse(binary.Left)
			writes = binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsElementAccessExpression(left) &&
				typeChecker.GetSymbolAtLocation(elementArgument(left)) == symbol
		}
		var called *ast.Node
		if ast.IsCallExpression(node) && ast.IsIdentifier(tsx.Unreparse(node.Expression())) {
			if calledSymbol := typeChecker.GetSymbolAtLocation(tsx.Unreparse(node.Expression())); calledSymbol != nil {
				called = calledSymbol.ValueDeclaration
			}
		}
		recurses := called != nil && (called == local.declaration || called == local.body)
		writesKey = writesKey || writes
		callsMerge = callsMerge || recurses
		if writes || recurses {
			unguarded = unguarded || !hasPrototypeKeyGuard(key, node, typeChecker, nil)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(loop)
	return writesKey && callsMerge && unguarded
}

// loopKey returns the loop's key identifier, nil where the TS returns undefined.
func loopKey(loop *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declaration := loop.Initializer()
	if !ast.IsVariableDeclarationList(declaration) || len(declaration.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	variable := declaration.AsVariableDeclarationList().Declarations.Nodes[0]
	if ast.IsIdentifier(variable.Name()) {
		return variable.Name()
	}
	if !ast.IsForOfStatement(loop) || !ast.IsArrayBindingPattern(variable.Name()) {
		return nil
	}
	source := unwrap(loop.Expression())
	if !ast.IsCallExpression(source) {
		return nil
	}
	callee := unwrap(source.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "entries" ||
		!coresyntaxast.IsUnshadowedGlobal(unwrap(callee.Expression()), "Object", typeChecker) {
		return nil
	}
	elements := variable.Name().Elements()
	if len(elements) == 0 {
		return nil
	}
	key := elements[0]
	// An array binding hole is an OmittedExpression in TypeScript, not a binding element.
	if key.Name() == nil || key.AsBindingElement().DotDotDotToken != nil || !ast.IsIdentifier(key.Name()) {
		return nil
	}
	return key.Name()
}

// A project-local recursive merge: a key loop that assigns `target[key]` and calls the function
// again.
func isUnguardedRecursiveMerge(local *localFunction, typeChecker *checker.Checker) bool {
	merges := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if (ast.IsForInStatement(node) || ast.IsForOfStatement(node)) && !merges {
			key := loopKey(node, typeChecker)
			merges = key != nil && hasUnguardedMergeStep(node, key, local, typeChecker)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(local.body)
	return merges
}

// localMergeCache is the WeakMap of the same name: function body -> whether it is an unguarded recursive merge.
var localMergeCache = rule.NewKey[map[*ast.Node]bool](unitID + ".localMerge")

func isCachedUnguardedRecursiveMerge(local *localFunction, typeChecker *checker.Checker) bool {
	cache := localMergeCache.InChecker(typeChecker, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	if cached, known := cache[local.body]; known {
		return cached
	}
	result := isUnguardedRecursiveMerge(local, typeChecker)
	cache[local.body] = result
	return result
}

func checkLocalMerge(call *ast.Node, context *model.SecurityRuleContext) {
	arguments := astkit.Arguments(call)
	if len(arguments) < 2 {
		return
	}
	local := localFunctionOf(call, context.Checker)
	if local == nil || !isCachedUnguardedRecursiveMerge(local, context.Checker) {
		return
	}
	for _, argument := range arguments[1:] {
		traced := wholeRequest(argument, context)
		if traced != nil {
			exposuremass.ReportTraced(context, model.TracedReport{Node: argument, RuleID: prototypePollutionRuleId, Message: reportMessage(traced.Label), Trace: traced})
			return
		}
	}
}

func prototypePollutionCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	checkLibraryCall(call, context)
	checkLocalMerge(call, context)
}
