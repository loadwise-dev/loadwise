package requestsql

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type axiosTimeoutState string

const (
	axiosTimeoutLimited          axiosTimeoutState = "limited"
	axiosTimeoutLimitedOrNullish axiosTimeoutState = "limited-or-nullish"
	axiosTimeoutNullish          axiosTimeoutState = "nullish"
	axiosTimeoutFalsy            axiosTimeoutState = "falsy"
	axiosTimeoutUnknown          axiosTimeoutState = "unknown"
)

type defaultsIdentity string

const (
	defaultsIdentityOriginal defaultsIdentity = "original"
	defaultsIdentityReplaced defaultsIdentity = "replaced"
	defaultsIdentityMaybe    defaultsIdentity = "maybe"
)

type axiosDefaultsState struct {
	timeout  axiosTimeoutState
	identity defaultsIdentity
}

type axiosNodeEffect struct {
	axiosDefaultsState
	mutates bool
	calls   bool
}

type axiosTimeoutScope struct {
	before            map[*ast.Node]axiosDefaultsState
	initializerLimits map[*ast.Node]bool
	endsLimited       bool
	// End of the last top-level statement that may call something without a limit, or -1.
	unlimitedCallEnd int
	identity         defaultsIdentity
}

type axiosCallMutation string

const (
	axiosMutationNone     axiosCallMutation = "none"
	axiosMutationTimeout  axiosCallMutation = "timeout"
	axiosMutationDefaults axiosCallMutation = "defaults"
	axiosMutationLimited  axiosCallMutation = "limited"
)

// axiosCaches holds the module-level WeakMaps of the TS (defaultTimeoutScopes, conciseBodyMutations,
// localHelperMutations, detachedHelperMutations, reassignedBindings, defaultsBindings). They are keyed by nodes, so one
// set belongs to one program; here it hangs off the program's checker. defaultsBindings is written while scopes are
// computed and read by later lookups, so the state is order dependent exactly like the TS maps.
type axiosCaches struct {
	defaultTimeoutScopes    map[*ast.Node]*axiosTimeoutScope
	conciseBodyMutations    map[*ast.Node]bool
	localHelperMutations    map[*ast.Node]axiosCallMutation
	detachedHelperMutations map[*ast.Node]axiosCallMutation
	reassignedBindings      map[*ast.SourceFile]map[*ast.Node]bool
	defaultsBindings        map[*ast.Node]defaultsIdentity
}

// axiosCachesKey holds the module-level WeakMaps of the TS, which are keyed by nodes of one program: the Go port keeps
// one set per program (reached through its checker).
var axiosCachesKey = rule.NewKey[*axiosCaches]("H-perf-request-sql.axiosCaches")

func axiosCachesOf(typeChecker *checker.Checker) *axiosCaches {
	return axiosCachesKey.InChecker(typeChecker, func() *axiosCaches {
		return &axiosCaches{
			defaultTimeoutScopes:    map[*ast.Node]*axiosTimeoutScope{},
			conciseBodyMutations:    map[*ast.Node]bool{},
			localHelperMutations:    map[*ast.Node]axiosCallMutation{},
			detachedHelperMutations: map[*ast.Node]axiosCallMutation{},
			reassignedBindings:      map[*ast.SourceFile]map[*ast.Node]bool{},
			defaultsBindings:        map[*ast.Node]defaultsIdentity{},
		}
	})
}

type packageTypeTest func(node *ast.Node, packages []string, typeNames []string) bool

var packageTypeTestKey = rule.NewKey[packageTypeTest]("H-perf-request-sql.packageTypeTest")

// ImportsDefaultAxios: `import axios from 'axios'`, `const axios = require('axios')` or an alias of either, for
// projects whose axios types do not resolve.
func ImportsDefaultAxios(receiver *ast.Node, typeChecker *checker.Checker) bool {
	binding := coresyntaxast.ResolveImportedBinding(receiver, typeChecker, nil)
	return binding != nil && binding.Module == "axios" && binding.Exported != nil &&
		(*binding.Exported == "default" || *binding.Exported == "*")
}

// IsDefaultAxios ports isDefaultAxios.
func IsDefaultAxios(receiver *ast.Node, context *rule.Context) bool {
	isPackageType := packageTypeTestKey.InFile(context, func() packageTypeTest {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	if isPackageType(receiver, []string{"axios"}, []string{"AxiosStatic"}) {
		return true
	}
	unresolved := context.Checker.GetTypeAtLocation(receiver).Flags()&checker.TypeFlagsAny != 0
	return unresolved && ImportsDefaultAxios(receiver, context.Checker)
}

func isAxiosDefaultsMember(value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(value) && !ast.IsElementAccessExpression(value) {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(value.Expression())
	name, ok := coresyntaxast.StaticMemberName(value)
	return ok && name == "defaults" && ast.IsIdentifier(receiver) && ImportsDefaultAxios(receiver, typeChecker)
}

func isAxiosDefaults(value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(value) {
		return isAxiosDefaultsMember(value, typeChecker)
	}
	if initializer := sharedmisc.ConstInitializer(value, typeChecker); initializer != nil {
		return isAxiosDefaultsMember(initializer, typeChecker)
	}
	var binding *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil && len(symbol.Declarations) > 0 {
		binding = symbol.Declarations[0]
	}
	if binding == nil || !ast.IsBindingElement(binding) || binding.Initializer() != nil ||
		binding.AsBindingElement().DotDotDotToken != nil || !ast.IsIdentifier(binding.Name()) ||
		!ast.IsObjectBindingPattern(tsx.Parent(binding)) {
		return false
	}
	if key, ok := coresyntaxast.StaticPropertyName(binding.PropertyNameOrName(), nil); !ok || key != "defaults" {
		return false
	}
	declaration := tsx.Parent(tsx.Parent(binding))
	if !ast.IsVariableDeclaration(declaration) || tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(declaration.Initializer())
	return receiver != nil && ast.IsIdentifier(receiver) && ImportsDefaultAxios(receiver, typeChecker)
}

func isAxiosTimeoutMutationTarget(target *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(target)
	if isAxiosDefaultsMember(value, typeChecker) {
		return true
	}
	if !ast.IsPropertyAccessExpression(value) && !ast.IsElementAccessExpression(value) {
		return false
	}
	key, hasKey := coresyntaxast.StaticMemberName(value)
	return (!hasKey || key == "timeout") && isAxiosDefaults(sharedmisc.UnwrapExpression(value.Expression()), typeChecker)
}

func axiosTimeoutValue(expression *ast.Node, typeChecker *checker.Checker) axiosTimeoutState {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		if initializer != nil && ast.GetSourceFileOfNode(initializer) == ast.GetSourceFileOfNode(value) && initializer.End() < value.Pos() {
			value = initializer
		}
	}
	if value.Kind == ast.KindNullKeyword || ast.IsVoidExpression(value) || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return axiosTimeoutNullish
	}
	if coresyntaxast.StaticFalsy(value, typeChecker) {
		return axiosTimeoutFalsy
	}
	if ast.IsNumericLiteral(value) {
		number, ok := jskit.ToNumber(value.Text())
		if ok && !math.IsInf(number, 0) && number > 0 {
			return axiosTimeoutLimited
		}
	}
	return axiosTimeoutUnknown
}

func objectAssignMutation(call *ast.Node, identity defaultsIdentity, typeChecker *checker.Checker) axiosCallMutation {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !(ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee)) {
		return axiosMutationNone
	}
	if name, ok := coresyntaxast.StaticMemberName(callee); !ok || name != "assign" ||
		!coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "Object", typeChecker) {
		return axiosMutationNone
	}
	callArguments := tsx.Arguments(call)
	if len(callArguments) < 2 {
		return axiosMutationNone
	}
	target, sources := callArguments[0], callArguments[1:]
	receiver := sharedmisc.UnwrapExpression(target)
	replacesDefaults := ast.IsIdentifier(receiver) && ImportsDefaultAxios(receiver, typeChecker)
	if !replacesDefaults &&
		(!isAxiosDefaults(receiver, typeChecker) || timeoutTargetIdentity(receiver, identity, typeChecker) == defaultsIdentityReplaced) {
		return axiosMutationNone
	}
	key := "timeout"
	if replacesDefaults {
		key = "defaults"
	}
	mayWrite := false
	for _, source := range sources {
		value := sharedmisc.UnwrapExpression(source)
		if !ast.IsObjectLiteralExpression(value) {
			mayWrite = true
			break
		}
		if property, unknown := coresyntaxast.EffectiveProperty(value, key, nil, 0); property != nil || unknown {
			mayWrite = true
			break
		}
	}
	if !mayWrite {
		return axiosMutationNone
	}
	if replacesDefaults {
		return axiosMutationDefaults
	}
	var source *ast.Node
	if len(sources) == 1 {
		source = sharedmisc.UnwrapExpression(sources[0])
	}
	if source != nil && ast.IsObjectLiteralExpression(source) && len(source.Properties()) == 1 {
		property := source.Properties()[0]
		if ast.IsPropertyAssignment(property) {
			if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok && name == "timeout" &&
				axiosTimeoutValue(property.Initializer(), typeChecker) == axiosTimeoutLimited {
				return axiosMutationLimited
			}
		}
	}
	return axiosMutationTimeout
}

func collectReassignedBindings(source *ast.SourceFile, typeChecker *checker.Checker) map[*ast.Node]bool {
	bindings := map[*ast.Node]bool{}
	pending := []*ast.Node{source.AsNode()}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsIdentifier(node) && ast.IsAssignmentTarget(node) {
			markAssignedDeclarations(bindings, node, typeChecker)
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	return bindings
}

// markAssignedDeclarations marks the declarations of the binding an assignment target writes.
func markAssignedDeclarations(bindings map[*ast.Node]bool, target *ast.Node, typeChecker *checker.Checker) {
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(tsx.Parent(target)) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(tsx.Parent(target))
	} else {
		symbol = typeChecker.GetSymbolAtLocation(target)
	}
	if symbol == nil {
		return
	}
	for _, declaration := range symbol.Declarations {
		bindings[declaration] = true
	}
}

func isReassigned(declaration *ast.Node, typeChecker *checker.Checker) bool {
	source := ast.GetSourceFileOfNode(declaration)
	caches := axiosCachesOf(typeChecker)
	if cached, ok := caches.reassignedBindings[source]; ok {
		return cached[declaration]
	}
	bindings := collectReassignedBindings(source, typeChecker)
	caches.reassignedBindings[source] = bindings
	return bindings[declaration]
}

type localHelper struct {
	helper *ast.Node
	body   *ast.Node
}

func isGeneratorFunction(function *ast.Node) bool {
	data := function.BodyData()
	return data != nil && data.AsteriskToken != nil
}

func resolveLocalHelper(call *ast.Node, typeChecker *checker.Checker) *localHelper {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsIdentifier(callee) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(call) {
		return nil
	}
	var helper *ast.Node
	if ast.IsFunctionDeclaration(declaration) {
		helper = declaration
	} else if ast.IsVariableDeclaration(declaration) && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 {
		helper = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	if helper == nil || (!ast.IsFunctionDeclaration(helper) && !ast.IsFunctionExpression(helper) && !ast.IsArrowFunction(helper)) ||
		helper.Body() == nil || isGeneratorFunction(helper) {
		return nil
	}
	return &localHelper{helper: helper, body: helper.Body()}
}

// isInertHelperCall: a helper that runs nothing cannot send a request or reach a handler during module load.
func isInertHelperCall(call *ast.Node, typeChecker *checker.Checker) bool {
	resolved := resolveLocalHelper(call, typeChecker)
	if resolved == nil {
		return false
	}
	helper, body := resolved.helper, resolved.body
	if len(tsx.Parameters(helper)) != 0 || !ast.IsBlock(body) {
		return false
	}
	for _, statement := range tsx.Statements(body) {
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		expression := sharedmisc.UnwrapExpression(statement.Expression())
		if !ast.IsCallExpression(expression) || !isPrimitiveConsoleLog(expression, typeChecker) {
			return false
		}
	}
	return !ast.IsFunctionDeclaration(helper) || !isReassigned(helper, typeChecker)
}

func localHelperMutation(call *ast.Node, identity defaultsIdentity, typeChecker *checker.Checker) axiosCallMutation {
	resolved := resolveLocalHelper(call, typeChecker)
	if resolved == nil {
		return axiosMutationNone
	}
	helper, body := resolved.helper, resolved.body

	// After a replacement, writes through the public property no longer reach the live defaults.
	detached := identity == defaultsIdentityReplaced
	caches := axiosCachesOf(typeChecker)
	cache := caches.localHelperMutations
	if detached {
		cache = caches.detachedHelperMutations
	}
	if cached, ok := cache[body]; ok {
		return cached
	}
	// Inspect one resolved helper body. Do not follow a chain of helper calls.
	var statement *ast.Node
	if ast.IsBlock(body) && len(tsx.Statements(body)) == 1 {
		statement = tsx.Statements(body)[0]
	}
	var write *ast.Node
	if statement != nil && ast.IsExpressionStatement(statement) {
		write = sharedmisc.UnwrapExpression(statement.Expression())
	}
	if len(tsx.Parameters(helper)) == 0 && write != nil && ast.IsBinaryExpression(write) &&
		write.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		ast.IsPropertyAccessExpression(write.AsBinaryExpression().Left) {
		left := write.AsBinaryExpression().Left
		if name, ok := coresyntaxast.StaticMemberName(left); ok && name == "timeout" &&
			isAxiosDefaultsMember(sharedmisc.UnwrapExpression(left.Expression()), typeChecker) &&
			axiosTimeoutValue(write.AsBinaryExpression().Right, typeChecker) == axiosTimeoutLimited &&
			(!ast.IsFunctionDeclaration(helper) || !isReassigned(helper, typeChecker)) {
			cache[body] = axiosMutationLimited
			return axiosMutationLimited
		}
	}
	start := axiosDefaultsState{timeout: axiosTimeoutUnknown, identity: defaultsIdentityOriginal}
	if detached {
		start = axiosDefaultsState{timeout: axiosTimeoutLimited, identity: defaultsIdentityReplaced}
	}
	result := axiosTimeoutAfterNode(body, start, typeChecker, false)
	mutation := axiosMutationNone
	if result.identity != start.identity {
		mutation = axiosMutationDefaults
	} else if (detached && result.timeout != start.timeout) || (!detached && result.mutates) {
		mutation = axiosMutationTimeout
	}
	cache[body] = mutation
	return mutation
}

func isPrimitiveConsoleLog(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "log" ||
		!coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "console", typeChecker) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if !ast.IsStringLiteralLike(sharedmisc.UnwrapExpression(argument)) {
			return false
		}
	}
	return true
}

func applyCallEffect(node *ast.Node, direct bool, effect *axiosNodeEffect, typeChecker *checker.Checker, inspectLocalHelpers bool) {
	assignment := objectAssignMutation(node, effect.identity, typeChecker)
	mutation := assignment
	if assignment == axiosMutationNone && inspectLocalHelpers {
		mutation = localHelperMutation(node, effect.identity, typeChecker)
	}
	definitelySetsTimeout := mutation == axiosMutationLimited && direct && node.AsCallExpression().QuestionDotToken == nil &&
		(assignment == axiosMutationLimited || len(tsx.Arguments(node)) == 0)
	if !effect.calls {
		effect.calls = !definitelySetsTimeout && !isPrimitiveConsoleLog(node, typeChecker) && !isInertHelperCall(node, typeChecker)
	}
	if mutation == axiosMutationNone {
		return
	}

	if mutation == axiosMutationDefaults {
		effect.identity = defaultsIdentityMaybe
	}
	// Object.assign may write through an alias captured before or after a replacement.
	written := effect.identity
	if assignment == axiosMutationLimited {
		written = timeoutTargetIdentity(sharedmisc.UnwrapExpression(tsx.Arguments(node)[0]), effect.identity, typeChecker)
	}
	if definitelySetsTimeout && written == defaultsIdentityOriginal {
		effect.timeout = axiosTimeoutLimited
	} else if !definitelySetsTimeout && assignment != axiosMutationDefaults {
		effect.timeout = axiosTimeoutUnknown
	}
	effect.mutates = true
}

// unaryMutationTarget returns nil when undefined.
func unaryMutationTarget(node *ast.Node) *ast.Node {
	if ast.IsDeleteExpression(node) {
		return node.Expression()
	}
	if ast.IsPostfixUnaryExpression(node) {
		return node.AsPostfixUnaryExpression().Operand
	}
	if ast.IsPrefixUnaryExpression(node) {
		prefix := node.AsPrefixUnaryExpression()
		if prefix.Operator == ast.KindPlusPlusToken || prefix.Operator == ast.KindMinusMinusToken {
			return prefix.Operand
		}
	}
	return nil
}

func replacementIdentity(node *ast.Node, direct bool, typeChecker *checker.Checker) defaultsIdentity {
	binary := node.AsBinaryExpression()
	if !direct || binary.OperatorToken.Kind != ast.KindEqualsToken {
		return defaultsIdentityMaybe
	}
	replacement := sharedmisc.UnwrapExpression(binary.Right)
	if ast.IsObjectLiteralExpression(replacement) {
		return defaultsIdentityReplaced
	}
	if identity, ok := boundDefaultsIdentity(replacement, typeChecker); ok {
		return identity
	}
	return defaultsIdentityMaybe
}

func boundDefaultsIdentity(expression *ast.Node, typeChecker *checker.Checker) (defaultsIdentity, bool) {
	if !ast.IsIdentifier(expression) {
		return "", false
	}
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	identity, ok := axiosCachesOf(typeChecker).defaultsBindings[symbol.Declarations[0]]
	return identity, ok
}

func timeoutTargetIdentity(receiver *ast.Node, identity defaultsIdentity, typeChecker *checker.Checker) defaultsIdentity {
	if !ast.IsIdentifier(receiver) {
		return identity
	}
	if bound, ok := boundDefaultsIdentity(receiver, typeChecker); ok {
		return bound
	}
	if identity == defaultsIdentityOriginal {
		return defaultsIdentityOriginal
	}
	return defaultsIdentityMaybe
}

func positiveOrNullish(state axiosTimeoutState) bool {
	return state == axiosTimeoutLimited || state == axiosTimeoutNullish || state == axiosTimeoutLimitedOrNullish
}

func timeoutAfterAssignment(previous axiosTimeoutState, operator ast.Kind, target defaultsIdentity, value axiosTimeoutState) axiosTimeoutState {
	if target == defaultsIdentityMaybe {
		// The write could hit the live defaults or the copied public property.
		if operator == ast.KindEqualsToken && value == axiosTimeoutLimited {
			return previous
		}
		return axiosTimeoutUnknown
	}
	if previous == axiosTimeoutLimitedOrNullish {
		if operator == ast.KindQuestionQuestionEqualsToken || operator == ast.KindBarBarEqualsToken {
			if value == axiosTimeoutLimited {
				return axiosTimeoutLimited
			}
			if positiveOrNullish(value) {
				return previous
			}
			return axiosTimeoutUnknown
		}
	}
	switch operator {
	case ast.KindEqualsToken:
		return value
	case ast.KindBarBarEqualsToken:
		if previous == axiosTimeoutNullish || previous == axiosTimeoutFalsy {
			return value
		}
		return previous
	case ast.KindQuestionQuestionEqualsToken:
		if previous == axiosTimeoutNullish {
			return value
		}
		return previous
	default:
		return axiosTimeoutUnknown
	}
}

func applyAssignmentEffect(node *ast.Node, direct bool, effect *axiosNodeEffect, typeChecker *checker.Checker) {
	binary := node.AsBinaryExpression()
	target := sharedmisc.UnwrapExpression(binary.Left)
	if !isAxiosTimeoutMutationTarget(target, typeChecker) {
		return
	}
	effect.mutates = true
	if isAxiosDefaultsMember(target, typeChecker) {
		// The exported property is a copy; bound Axios methods still use the original object.
		effect.identity = replacementIdentity(node, direct, typeChecker)
		return
	}
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		effect.timeout = axiosTimeoutUnknown
		return
	}
	if name, ok := coresyntaxast.StaticMemberName(target); !ok || name != "timeout" {
		effect.timeout = axiosTimeoutUnknown
		return
	}

	targetIdentity := timeoutTargetIdentity(sharedmisc.UnwrapExpression(target.Expression()), effect.identity, typeChecker)
	if targetIdentity == defaultsIdentityReplaced {
		return
	}
	if !direct {
		effect.timeout = axiosTimeoutUnknown
		return
	}
	effect.timeout = timeoutAfterAssignment(effect.timeout, binary.OperatorToken.Kind, targetIdentity, axiosTimeoutValue(binary.Right, typeChecker))
}

func simpleBranchTimeout(statement *ast.Node, typeChecker *checker.Checker) axiosTimeoutState {
	body := statement
	if ast.IsBlock(statement) && len(tsx.Statements(statement)) == 1 {
		body = tsx.Statements(statement)[0]
	}
	if !ast.IsExpressionStatement(body) {
		return axiosTimeoutUnknown
	}
	assignment := sharedmisc.UnwrapExpression(body.Expression())
	if assignment == nil || !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return axiosTimeoutUnknown
	}
	target := sharedmisc.UnwrapExpression(assignment.AsBinaryExpression().Left)
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return axiosTimeoutUnknown
	}
	if name, ok := coresyntaxast.StaticMemberName(target); !ok || name != "timeout" ||
		!isAxiosDefaultsMember(sharedmisc.UnwrapExpression(target.Expression()), typeChecker) {
		return axiosTimeoutUnknown
	}
	value := sharedmisc.UnwrapExpression(assignment.AsBinaryExpression().Right)
	if !ast.IsNumericLiteral(value) && value.Kind != ast.KindNullKeyword && !coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return axiosTimeoutUnknown
	}
	return axiosTimeoutValue(value, typeChecker)
}

func joinBranchTimeouts(statement *ast.Node, effect *axiosNodeEffect, typeChecker *checker.Checker) {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement == nil || effect.identity != defaultsIdentityOriginal {
		return
	}
	thenTimeout := simpleBranchTimeout(statement.AsIfStatement().ThenStatement, typeChecker)
	elseTimeout := simpleBranchTimeout(statement.AsIfStatement().ElseStatement, typeChecker)
	if !positiveOrNullish(thenTimeout) || !positiveOrNullish(elseTimeout) {
		return
	}
	if thenTimeout == elseTimeout {
		effect.timeout = thenTimeout
	} else {
		effect.timeout = axiosTimeoutLimitedOrNullish
	}
}

func axiosTimeoutAfterNode(body *ast.Node, previous axiosDefaultsState, typeChecker *checker.Checker, inspectLocalHelpers bool) *axiosNodeEffect {
	var direct *ast.Node
	if ast.IsExpressionStatement(body) {
		direct = sharedmisc.UnwrapExpression(body.Expression())
	}
	effect := &axiosNodeEffect{axiosDefaultsState: axiosDefaultsState{timeout: previous.timeout, identity: previous.identity}}
	coresyntaxast.ForEachExecutedNode(body, func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			applyCallEffect(node, node == direct, effect, typeChecker, inspectLocalHelpers)
			return
		}
		if ast.IsNewExpression(node) {
			effect.calls = true
			return
		}
		if ast.IsBinaryExpression(node) {
			if ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
				applyAssignmentEffect(node, node == direct, effect, typeChecker)
			}
			return
		}
		target := sharedmisc.UnwrapExpression(unaryMutationTarget(node))
		if target == nil || !isAxiosTimeoutMutationTarget(target, typeChecker) {
			return
		}
		if isAxiosDefaultsMember(target, typeChecker) {
			if node == direct && ast.IsDeleteExpression(node) {
				effect.identity = defaultsIdentityReplaced
			} else {
				effect.identity = defaultsIdentityMaybe
			}
		} else if (ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target)) &&
			timeoutTargetIdentity(sharedmisc.UnwrapExpression(target.Expression()), effect.identity, typeChecker) != defaultsIdentityReplaced {
			effect.timeout = axiosTimeoutUnknown
		}
		effect.mutates = true
	})
	joinBranchTimeouts(body, effect, typeChecker)
	return effect
}

type enclosingStatementOf struct {
	statement *ast.Node
	scope     *ast.Node
}

func containingStatement(node *ast.Node) *enclosingStatementOf {
	for ancestor := node; tsx.Parent(ancestor) != nil; ancestor = tsx.Parent(ancestor) {
		scope := tsx.Parent(ancestor)
		if ast.IsStatement(ancestor) && (ast.IsBlock(scope) || ast.IsSourceFile(scope)) {
			return &enclosingStatementOf{statement: ancestor, scope: scope}
		}
	}
	return nil
}

// moduleDefaultsForHandler returns nil when undefined.
func moduleDefaultsForHandler(handler *ast.Node, typeChecker *checker.Checker) *axiosDefaultsState {
	enclosing := containingStatement(handler)
	if enclosing == nil || !ast.IsSourceFile(enclosing.scope) {
		return nil
	}
	scope, statement := enclosing.scope, enclosing.statement
	if handler != statement {
		if !ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler) {
			return nil
		}
		initializer := handler
		for sharedmisc.UnwrapExpression(tsx.Parent(initializer)) == handler {
			initializer = tsx.Parent(initializer)
		}
		declaration := tsx.Parent(initializer)
		directlyExported := ast.IsExportAssignment(statement) && !statement.AsExportAssignment().IsExportEquals &&
			statement.AsExportAssignment().Expression == initializer
		constantHandler := ast.IsVariableDeclaration(declaration) && declaration.Initializer() == initializer &&
			ast.IsVariableDeclarationList(tsx.Parent(declaration)) && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 &&
			tsx.Parent(tsx.Parent(declaration)) == statement
		if !directlyExported && !constantHandler {
			return nil
		}
	} else if !ast.IsFunctionDeclaration(handler) {
		return nil
	}

	module := axiosTimeoutScopeOf(scope, typeChecker)
	before, hasBefore := module.before[statement]
	// A handler may also be called while the module is still loading. A function declaration is hoisted, so setup
	// written below it still applies unless something may call it first.
	// A constant handler cannot run before its declaration; a hoisted one can run from the start.
	hoisted := ast.IsFunctionDeclaration(handler)
	limit := statement.Pos()
	if hoisted {
		limit = -1
	}
	calledEarly := module.unlimitedCallEnd > limit
	limited := module.endsLimited && !calledEarly && (hoisted || (hasBefore && before.timeout == axiosTimeoutLimited))
	identity := defaultsIdentityMaybe
	if hasBefore && before.identity == module.identity {
		identity = module.identity
	}
	timeout := axiosTimeoutUnknown
	if limited {
		timeout = axiosTimeoutLimited
	}
	return &axiosDefaultsState{timeout: timeout, identity: identity}
}

func recordDefaultsBinding(declaration *ast.Node, identity defaultsIdentity, typeChecker *checker.Checker) {
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if initializer == nil || tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return
	}
	caches := axiosCachesOf(typeChecker)
	if ast.IsIdentifier(declaration.Name()) && isAxiosDefaultsMember(initializer, typeChecker) {
		caches.defaultsBindings[declaration] = identity
	} else if ast.IsObjectBindingPattern(declaration.Name()) && ast.IsIdentifier(initializer) &&
		ImportsDefaultAxios(initializer, typeChecker) {
		for _, binding := range declaration.Name().Elements() {
			if binding.Initializer() != nil || binding.AsBindingElement().DotDotDotToken != nil || !ast.IsIdentifier(binding.Name()) {
				return
			}
			key, ok := coresyntaxast.StaticPropertyName(binding.PropertyNameOrName(), nil)
			if !ok {
				return
			}
			if key == "defaults" {
				caches.defaultsBindings[binding] = identity
			}
		}
	}
}

func initialTimeoutState(scope *ast.Node, typeChecker *checker.Checker) axiosDefaultsState {
	if ast.IsSourceFile(scope) {
		return axiosDefaultsState{timeout: axiosTimeoutFalsy, identity: defaultsIdentityOriginal}
	}
	unknown := axiosDefaultsState{timeout: axiosTimeoutUnknown, identity: defaultsIdentityOriginal}
	if ast.IsFunctionLike(tsx.Parent(scope)) {
		if state := moduleDefaultsForHandler(tsx.Parent(scope), typeChecker); state != nil {
			return *state
		}
		return unknown
	}
	outer := containingStatement(scope)
	if outer != nil {
		if state, ok := axiosTimeoutScopeOf(outer.scope, typeChecker).before[outer.statement]; ok {
			return state
		}
	}
	return unknown
}

func mayCallWithoutLimit(next *axiosNodeEffect, previous axiosDefaultsState) bool {
	return next.calls && (next.mutates || previous.timeout != axiosTimeoutLimited)
}

func trackDeclarationList(declarations []*ast.Node, initial axiosDefaultsState, initializerLimits map[*ast.Node]bool, typeChecker *checker.Checker) (axiosDefaultsState, bool) {
	state := initial
	calledWithoutLimit := false
	for _, declaration := range declarations {
		if declaration.Initializer() == nil {
			continue
		}
		recordDefaultsBinding(declaration, state.identity, typeChecker)
		// Walking from the declaration keeps an uncalled function initializer from counting as executed.
		next := axiosTimeoutAfterNode(declaration, state, typeChecker, true)
		initializerLimits[declaration] = state.timeout == axiosTimeoutLimited && !next.mutates
		calledWithoutLimit = calledWithoutLimit || mayCallWithoutLimit(next, state)
		state = next.axiosDefaultsState
	}
	return state, calledWithoutLimit
}

func axiosTimeoutScopeOf(scope *ast.Node, typeChecker *checker.Checker) *axiosTimeoutScope {
	caches := axiosCachesOf(typeChecker)
	if cached, ok := caches.defaultTimeoutScopes[scope]; ok {
		return cached
	}

	state := initialTimeoutState(scope, typeChecker)
	before := map[*ast.Node]axiosDefaultsState{}
	initializerLimits := map[*ast.Node]bool{}
	unlimitedCallEnd := -1
	for _, statement := range tsx.Statements(scope) {
		if ast.IsFunctionDeclaration(statement) {
			before[statement] = state
			continue
		}
		declarations := variableDeclarations(statement)
		if len(declarations) > 1 {
			before[statement] = state
			nextState, calledWithoutLimit := trackDeclarationList(declarations, state, initializerLimits, typeChecker)
			if calledWithoutLimit {
				unlimitedCallEnd = statement.End()
			}
			state = nextState
			continue
		}
		if len(declarations) == 1 {
			recordDefaultsBinding(declarations[0], state.identity, typeChecker)
		}
		next := axiosTimeoutAfterNode(statement, state, typeChecker, true)
		if next.mutates && !ast.IsBlock(statement) {
			before[statement] = axiosDefaultsState{timeout: axiosTimeoutUnknown, identity: next.identity}
		} else {
			before[statement] = state
		}
		if mayCallWithoutLimit(next, state) {
			unlimitedCallEnd = statement.End()
		}
		state = next.axiosDefaultsState
	}
	evidence := &axiosTimeoutScope{
		before:            before,
		initializerLimits: initializerLimits,
		endsLimited:       state.timeout == axiosTimeoutLimited,
		unlimitedCallEnd:  unlimitedCallEnd,
		identity:          state.identity,
	}
	caches.defaultTimeoutScopes[scope] = evidence
	return evidence
}

// variableDeclarations are the declarations of a variable statement, none for any other statement.
func variableDeclarations(statement *ast.Node) []*ast.Node {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	return statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
}

// HasPriorAxiosTimeout ports hasPriorAxiosTimeout.
func HasPriorAxiosTimeout(call *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) bool {
	if !ImportsDefaultAxios(receiver, typeChecker) {
		return false
	}
	enclosing := containingStatement(call)
	if enclosing == nil {
		return false
	}
	scope, statement := enclosing.scope, enclosing.statement
	caches := axiosCachesOf(typeChecker)
	for child, ancestor := call, tsx.Parent(call); ancestor != statement; child, ancestor = ancestor, tsx.Parent(ancestor) {
		if ast.IsArrowFunction(ancestor) && tsx.Unreparse(ancestor.Body()) == child && !ast.IsBlock(ancestor.Body()) {
			defaults := moduleDefaultsForHandler(ancestor, typeChecker)
			if defaults == nil || defaults.timeout != axiosTimeoutLimited {
				return false
			}
			// A concise body has no statement boundary to prove whether a write precedes the call.
			body := ancestor.Body()
			mutates, known := caches.conciseBodyMutations[body]
			if !known {
				mutates = axiosTimeoutAfterNode(body, *defaults, typeChecker, true).mutates
				caches.conciseBodyMutations[body] = mutates
			}
			return !mutates
		}
		if ast.IsFunctionLike(ancestor) {
			return false
		}
		if ast.IsVariableDeclaration(ancestor) && ast.IsVariableStatement(statement) &&
			tsx.Parent(ancestor) == statement.AsVariableStatement().DeclarationList {
			if limited, ok := axiosTimeoutScopeOf(scope, typeChecker).initializerLimits[ancestor]; ok {
				return limited
			}
		}
	}
	before, ok := axiosTimeoutScopeOf(scope, typeChecker).before[statement]
	return ok && before.timeout == axiosTimeoutLimited
}
