package corejsonreact

// Hooks are recognised by their import from react, never by name alone.
import (
	"encoding/json"
	"math"
	"math/big"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/corejsonworking"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coresignal"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/jsxruntime"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/loggerconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func init() {
	rule.Register(rule.Entry{
		Hook: rel.HookFile,
		Name: "react-bugs#checkReactBugs",
		Unit: "R-rel-core-json-react",
		Rules: []string{
			"next-server-env-in-client", "react-async-effect-callback", "react-effect-sets-state-every-render",
			"react-list-missing-key", "react-state-mutated-in-place",
			"angular-async-effect-callback", "solid-async-effect-callback", "solid-effect-writes-read-signal",
			"svelte-async-effect-callback", "vue-async-effect-callback", "angular-signal-mutated-in-place",
			"lit-state-mutated-in-place", "solid-signal-mutated-in-place",
		},
		Direct: func(context *rule.Context, arguments map[string]json.RawMessage) {
			var jsxImportSource string
			_ = json.Unmarshal(arguments["projectJsxImportSource"], &jsxImportSource)
			file := rel.RelativeFile(context)
			for _, finding := range checkReactBugs(context, file, jsxImportSource) {
				context.Emit(finding)
			}
		},
		File: func(context *rule.Context) {
			for _, finding := range checkReactBugs(context, rel.RelativeFile(context), context.Program.Options.JsxImportSource) {
				context.Emit(finding)
			}
		},
	})
}

type serverBranch string

const (
	whenTrue        serverBranch = "whenTrue"
	whenFalse       serverBranch = "whenFalse"
	clientDirective              = "use client"
)

var (
	// JSX runtimes where list items are not reconciled by key.
	keylessJsxModules = jsre.MustCompile(`^(?:solid-js|@solidjs\/|vue|@vue\/|@builder\.io\/qwik|@stencil\/core)`, "")
	// Next.js inlines these into the browser bundle.
	browserSafeEnvironmentName = jsre.MustCompile(`^(?:NEXT_PUBLIC_|NODE_ENV$|NEXT_RUNTIME$)`, "")
	scriptFile                 = jsre.MustCompile(`\.[cm]?js$`, "")
	jsxFile                    = jsre.MustCompile(`\.[jt]sx$`, "")
	fileWithJsx                = jsre.MustCompile(`\.(?:[jt]sx|[cm]?js)$`, "")
)

func hasBlockBody(declaration *ast.Node) bool {
	return declaration.Body() != nil
}

// An inline function, or a function declared elsewhere in the file and passed by name.
func functionBodyOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if node == nil {
		return nil
	}
	target := coresyntaxast.WithoutParentheses(tsx.Unreparse(node))
	if ast.IsArrowFunction(target) || ast.IsFunctionExpression(target) {
		return target
	}
	if !ast.IsIdentifier(target) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(target)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	// An overloaded function has body-less signatures before its implementation.
	for _, candidate := range symbol.Declarations {
		if ast.IsFunctionDeclaration(candidate) && hasBlockBody(candidate) {
			return candidate
		}
	}
	declaration := symbol.Declarations[0]
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	initializer := coresyntaxast.WithoutParentheses(tsx.Unreparse(declaration.Initializer()))
	if ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer) {
		return initializer
	}
	return nil
}

func isAsync(callback *ast.Node) bool {
	return ast.HasSyntacticModifier(callback, ast.ModifierFlagsAsync)
}

func checkAsyncEffect(effect *ast.Node, context *rule.Context, file string, findings *[]*rule.Finding) {
	callback := functionBodyOf(corejsonworking.StableEffectCallback(effect, context.Checker), context.Checker)
	if callback == nil || !isAsync(callback) {
		return
	}
	// A callback declared in another file has offsets that mean nothing here, so point at the effect call.
	if ast.GetSourceFileOfNode(callback) != context.File {
		callback = effect
	}
	*findings = append(*findings, coreresource.FindingAt(context.File, file, callback, "react-async-effect-callback",
		"An async effect callback returns a promise, which React treats as the cleanup function: React warns, the effect never cleans up, and a rejection goes unhandled. Declare an async function inside the effect and call it."))
}

// A bare return hands back undefined, so it counts as a result that never changes the value.
func updaterResults(updater *ast.Node) []*ast.Node {
	body := tsx.Unreparse(updater.Body())
	if !ast.IsBlock(body) {
		return []*ast.Node{sharedmisc.UnwrapExpression(body)}
	}
	var results []*ast.Node
	collections.WalkSkippingFunctions(body, func(node *ast.Node) {
		if ast.IsReturnStatement(node) {
			expression := tsx.Unreparse(node.Expression())
			if expression != nil {
				expression = sharedmisc.UnwrapExpression(expression)
			}
			results = append(results, expression)
		}
	})
	// Running off the end returns undefined too.
	if !alwaysExits(body) {
		results = append(results, nil)
	}
	return results
}

func alwaysExits(statement *ast.Node) bool {
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
		return true
	}
	if ast.IsBlock(statement) {
		return slices.ContainsFunc(tsx.Statements(statement), alwaysExits)
	}
	if !ast.IsIfStatement(statement) {
		return false
	}
	branch := statement.AsIfStatement()
	return branch.ElseStatement != nil && alwaysExits(branch.ThenStatement) && alwaysExits(branch.ElseStatement)
}

// prev => prev, prev || true, prev + 0, and prev + ” settle on a value React bails out on.
// prev + 1, !prev, and [...prev, x] never do.
func changesValue(result, previousParameter, initialValue *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsArrayLiteralExpression(result) || ast.IsObjectLiteralExpression(result) {
		return true
	}
	if ast.IsPrefixUnaryExpression(result) && result.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		// Only negating the updater parameter flips the prior state on every run.
		operand := coresyntaxast.WithoutParentheses(tsx.Unreparse(result.AsPrefixUnaryExpression().Operand))
		if !ast.IsIdentifier(operand) {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(operand)
		return symbol != nil && slices.Contains(symbol.Declarations, previousParameter)
	}
	return shiftsState(result, typeChecker.GetSymbolAtLocation(previousParameter.Name()), initialValue, typeChecker)
}

func finite(number float64) bool { return !math.IsInf(number, 0) && !math.IsNaN(number) }

func numberValue(text string) float64 {
	if number, ok := jskit.ToNumber(text); ok {
		return number
	}
	return math.NaN()
}

// Numeric updates to NaN and infinities settle immediately. Subtraction also coerces nonnumeric strings to NaN.
func settlesOnNonfinite(initial *ast.Node, operator ast.Kind, typeChecker *checker.Checker) bool {
	if initial == nil {
		return true
	}
	value := sharedmisc.UnwrapExpression(initial)
	if ast.IsStringLiteralLike(value) {
		return operator == ast.KindMinusToken && !finite(numberValue(value.Text()))
	}
	if ast.IsPrefixUnaryExpression(value) {
		unary := value.AsPrefixUnaryExpression()
		if unary.Operator == ast.KindMinusToken || unary.Operator == ast.KindPlusToken {
			value = sharedmisc.UnwrapExpression(unary.Operand)
		}
	}
	if ast.IsNumericLiteral(value) {
		return !finite(numberValue(value.Text()))
	}
	if member, ok := coresyntaxast.MemberAccess(value); ok {
		switch member.Name {
		case "NaN", "POSITIVE_INFINITY", "NEGATIVE_INFINITY":
			return coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(member.Receiver), "Number", typeChecker)
		}
	}
	return ast.IsVoidExpression(value) ||
		coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) ||
		coresyntaxast.IsUnshadowedGlobal(value, "NaN", typeChecker) ||
		coresyntaxast.IsUnshadowedGlobal(value, "Infinity", typeChecker)
}

type numericLiteral struct {
	number  float64
	integer *big.Int
}

func literalNumber(expression *ast.Node) *numericLiteral {
	value := sharedmisc.UnwrapExpression(expression)
	operand := value
	if ast.IsPrefixUnaryExpression(value) {
		operand = sharedmisc.UnwrapExpression(value.AsPrefixUnaryExpression().Operand)
	}
	if ast.IsBigIntLiteral(operand) {
		digits, ok := coresyntaxast.LiteralKey(value)
		if !ok {
			return nil
		}
		integer, _ := new(big.Int).SetString(digits, 10)
		return &numericLiteral{integer: integer}
	}
	if ast.IsNumericLiteral(value) {
		return &numericLiteral{number: numberValue(value.Text())}
	}
	if !ast.IsPrefixUnaryExpression(value) {
		return nil
	}
	unary := value.AsPrefixUnaryExpression()
	operand = tsx.Unreparse(unary.Operand)
	if !ast.IsNumericLiteral(operand) {
		return nil
	}
	switch unary.Operator {
	case ast.KindMinusToken:
		return &numericLiteral{number: -numberValue(operand.Text())}
	case ast.KindPlusToken:
		return &numericLiteral{number: numberValue(operand.Text())}
	}
	return nil
}

// Object.is distinguishes the two signed zeros and treats NaNs as equal.
func sameNumber(left, right float64) bool {
	return math.Float64bits(left) == math.Float64bits(right) || (math.IsNaN(left) && math.IsNaN(right))
}

// A reflected update is a loop only if the two values actually alternate after rounding.
func alternates(initial *numericLiteral, constant float64) bool {
	if initial == nil {
		return false
	}
	next := constant - initial.number
	again := constant - next
	return finite(next) && !sameNumber(next, again) && sameNumber(constant-again, next)
}

func shiftsState(value *ast.Node, stateSymbol *ast.Symbol, initialValue *ast.Node, typeChecker *checker.Checker) bool {
	if stateSymbol == nil || !ast.IsBinaryExpression(value) {
		return false
	}
	binary := value.AsBinaryExpression()
	kind := binary.OperatorToken.Kind
	if kind != ast.KindPlusToken && kind != ast.KindMinusToken {
		return false
	}
	isState := func(operand *ast.Node) bool {
		return ast.IsIdentifier(operand) && typeChecker.GetSymbolAtLocation(operand) == stateSymbol
	}
	left, right := sharedmisc.UnwrapExpression(binary.Left), sharedmisc.UnwrapExpression(binary.Right)
	stateFirst := isState(left)
	if !stateFirst && !isState(right) {
		return false
	}
	step := left
	if stateFirst {
		step = right
	}
	if ast.IsStringLiteralLike(step) {
		return kind == ast.KindPlusToken && step.Text() != ""
	}
	amount := literalNumber(step)
	if amount == nil {
		return false
	}
	var initial *numericLiteral
	if initialValue != nil {
		initial = literalNumber(initialValue)
	}
	reflected := !stateFirst && kind == ast.KindMinusToken
	// BigInt arithmetic is exact. Mixing a number with a bigint throws instead of scheduling another render.
	if amount.integer != nil {
		if initial == nil || initial.integer == nil {
			return false
		}
		if reflected {
			return new(big.Int).Sub(amount.integer, initial.integer).Cmp(initial.integer) != 0
		}
		return amount.integer.Sign() != 0
	}
	if (initial != nil && initial.integer != nil) || !finite(amount.number) || settlesOnNonfinite(initialValue, kind, typeChecker) {
		return false
	}
	if reflected {
		return alternates(initial, amount.number)
	}
	if initial == nil {
		return amount.number != 0
	}
	next := initial.number + amount.number
	if kind == ast.KindMinusToken {
		next = initial.number - amount.number
	}
	return amount.number != 0 && finite(next) && !sameNumber(initial.number, next)
}

func returnsOrThrows(statement *ast.Node) bool {
	exits := false
	collections.WalkSkippingFunctions(statement, func(node *ast.Node) {
		if ast.IsReturnStatement(node) || ast.IsThrowStatement(node) {
			exits = true
		}
	})
	return exits
}

// A setter given the value it already holds bails out of the re-render, so only arguments that are a new object,
// array or computed number each time keep the loop going.
func isFreshValue(argument *ast.Node, setter *corejsonworking.StateSetter, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if ast.IsObjectLiteralExpression(value) || ast.IsArrayLiteralExpression(value) || ast.IsNewExpression(value) {
		return true
	}
	if shiftsState(value, setter.StateSymbol, setter.InitialValue, typeChecker) {
		return true
	}
	if ast.IsCallExpression(value) {
		// Date.now() can repeat within one millisecond, so the clock is not a guaranteed change.
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
		// Strings and user-defined methods can return stable values with these same names.
		switch method, _ := coresyntaxast.StaticMemberName(callee); method {
		case "map", "filter", "slice", "concat", "flat", "flatMap", "toSorted", "toReversed", "toSpliced", "with":
			if ast.IsOptionalChain(value) {
				result := typeChecker.GetTypeAtLocation(value)
				if typeChecker.GetNonNullableType(result) != result {
					return false
				}
			}
			return collections.IsStandardArrayCall(value, typeChecker)
		}
		return false
	}
	updater := functionBodyOf(value, typeChecker)
	if updater == nil {
		return false
	}
	results := updaterResults(updater)
	parameters := tsx.Parameters(updater)
	for _, result := range results {
		if result == nil {
			return false
		}
		if len(parameters) == 0 {
			if !ast.IsObjectLiteralExpression(result) && !ast.IsArrayLiteralExpression(result) && !ast.IsNewExpression(result) {
				return false
			}
		} else if !changesValue(result, parameters[0], setter.InitialValue, typeChecker) {
			return false
		}
	}
	return len(results) > 0
}

func freshSetterCall(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	call := coresyntaxast.WithoutParentheses(tsx.Unreparse(expression))
	if !ast.IsCallExpression(call) {
		return nil
	}
	setter := corejsonworking.StateSetterCalledBy(call, typeChecker)
	if setter == nil {
		return nil
	}
	arguments := tsx.Arguments(call)
	if len(arguments) > 0 && isFreshValue(tsx.Unreparse(arguments[0]), setter, typeChecker) {
		return call
	}
	return nil
}

func unconditionalSetterCall(body *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsBlock(body) {
		if ast.IsExpression(body) {
			return freshSetterCall(body, typeChecker)
		}
		return nil
	}
	for _, statement := range tsx.Statements(body) {
		// return setItems([]) still runs the setter before it leaves.
		if ast.IsReturnStatement(statement) {
			if statement.Expression() == nil {
				return nil
			}
			return freshSetterCall(statement.Expression(), typeChecker)
		}
		// A guard before the call (an early return, a thrown error) makes the update conditional.
		if returnsOrThrows(statement) && !ast.IsExpressionStatement(statement) {
			return nil
		}
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		if call := freshSetterCall(statement.Expression(), typeChecker); call != nil {
			return call
		}
	}
	return nil
}

// React treats an explicit undefined like an omitted dependency array.
func hasNoDependencies(effect *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(effect)
	if len(arguments) == 1 {
		return true
	}
	if len(arguments) != 2 {
		return false
	}
	dependencies := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[1]))
	return dependencies.Kind == ast.KindVoidExpression || coresyntaxast.IsUnshadowedGlobal(dependencies, "undefined", typeChecker)
}

func checkEffectLoops(effects []*ast.Node, context *rule.Context, file string, findings *[]*rule.Finding) {
	for _, effect := range effects {
		if !hasNoDependencies(effect, context.Checker) {
			continue
		}
		callback := functionBodyOf(corejsonworking.StableEffectCallback(effect, context.Checker), context.Checker)
		if callback == nil {
			continue
		}
		setterCall := unconditionalSetterCall(tsx.Unreparse(callback.Body()), context.Checker)
		if setterCall == nil {
			continue
		}
		if ast.GetSourceFileOfNode(setterCall) != context.File {
			setterCall = effect
		}
		*findings = append(*findings, coreresource.FindingAt(context.File, file, setterCall, "react-effect-sets-state-every-render",
			"This effect has no dependency array and sets state to a new value on every run, so each render schedules another render without end. Add a dependency array or move the update into an event handler."))
	}
}

func jsxAttributes(element *ast.Node) []*ast.Node {
	if ast.IsJsxSelfClosingElement(element) {
		return element.Attributes().Properties()
	}
	if ast.IsJsxElement(element) {
		return element.AsJsxElement().OpeningElement.Attributes().Properties()
	}
	return nil
}

// React uses a key whenever the supplied value is not undefined, including null.
func undefinedKey(value *ast.Node, typeChecker *checker.Checker) bool {
	value = sharedmisc.UnwrapExpression(value)
	return value != nil && (ast.IsVoidExpression(value) ||
		typeChecker != nil && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker))
}

func explicitKey(attribute *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsJsxAttribute(attribute) || !ast.IsIdentifier(attribute.Name()) || attribute.Name().Text() != "key" {
		return false
	}
	value := attribute.Initializer()
	return value == nil || !ast.IsJsxExpression(value) || !undefinedKey(value.Expression(), typeChecker)
}

func spreadMaySupplyKey(expression *ast.Node, typeChecker *checker.Checker) bool {
	object := sharedmisc.UnwrapExpression(expression)
	if !ast.IsObjectLiteralExpression(object) || slices.ContainsFunc(object.Properties(), ast.IsGetAccessorDeclaration) {
		return true
	}
	options := coresyntaxast.EffectivePropertyOptions{Checker: typeChecker, GuardSpreadGetters: true}
	property, unknown := coresyntaxast.EffectiveProperty(object, "key", &options, 0)
	return unknown || property != nil && (!ast.IsPropertyAssignment(property) || !undefinedKey(property.Initializer(), typeChecker))
}

func hasKeyOrSpread(element *ast.Node, typeChecker *checker.Checker) bool {
	for _, attribute := range jsxAttributes(element) {
		if explicitKey(attribute, typeChecker) ||
			ast.IsJsxSpreadAttribute(attribute) && spreadMaySupplyKey(attribute.Expression(), typeChecker) {
			return true
		}
	}
	return false
}

func renderedRoots(expression *ast.Node) []*ast.Node {
	value := coresyntaxast.WithoutParentheses(tsx.Unreparse(expression))
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return append(renderedRoots(conditional.WhenTrue), renderedRoots(conditional.WhenFalse)...)
	}
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		return renderedRoots(value.AsBinaryExpression().Right)
	}
	return []*ast.Node{value}
}

func returnedFrom(callback *ast.Node) []*ast.Node {
	body := tsx.Unreparse(callback.Body())
	if !ast.IsBlock(body) {
		return renderedRoots(body)
	}
	var returned []*ast.Node
	collections.WalkSkippingFunctions(body, func(node *ast.Node) {
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			returned = append(returned, renderedRoots(node.Expression())...)
		}
	})
	return returned
}

func isJsxItem(expression *ast.Node) bool {
	return ast.IsJsxElement(expression) || ast.IsJsxSelfClosingElement(expression) || ast.IsJsxFragment(expression)
}

func isReactChildrenHelper(receiver *ast.Node) bool {
	name := coresyntaxast.WithoutParentheses(tsx.Unreparse(receiver))
	if ast.IsPropertyAccessExpression(name) {
		name = name.Name()
	}
	return ast.IsIdentifier(name) && name.Text() == "Children"
}

// Known non-array receivers (immutable collections, observables) are left alone; an unresolved type is trusted.
func mayBeArray(receiver *ast.Node, typeChecker *checker.Checker) bool {
	receiverType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(receiver))
	if receiverType.Flags()&checker.TypeFlagsAny != 0 {
		return true
	}
	members := []*checker.Type{receiverType}
	if receiverType.IsUnion() {
		members = receiverType.Types()
	}
	for _, member := range members {
		if !typeChecker.IsArrayType(member) && !checker.IsTupleType(member) {
			return false
		}
	}
	return true
}

// A mapped array stored in a record is not necessarily rendered as a list. Follow
// the receiving prop before deciding whether the elements already have keyed parents.
func mappedIntoKeyedSlots(call *ast.Node, typeChecker *checker.Checker) bool {
	field := call.Parent
	if !ast.IsPropertyAssignment(field) || !ast.IsIdentifier(field.Name()) {
		return false
	}
	callback := sharedmisc.OutermostExpression(field.Parent).Parent
	if !ast.IsArrowFunction(callback) || inlineMapper(callback.Parent) != callback {
		return false
	}
	mapper := soleRenderingMapper(receivingPropUses(callback.Parent.Parent, typeChecker), typeChecker)
	return mapper != nil && onlyKeyedSlots(mapper, field.Name().Text(), typeChecker)
}

// A local array can supply individual children to a second map. Any other
// consumer could still render the whole array, so keep the normal warning.
func mappedListUse(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	// A custom filter callback can also render or retain the whole input array.
	if filtered := listMethodCall(call, "filter"); filtered != nil {
		args := tsx.Arguments(filtered)
		if len(args) != 1 || !coresyntaxast.IsUnshadowedGlobal(args[0], "Boolean", typeChecker) {
			return nil
		}
		call = filtered
	}
	if ast.IsJsxExpression(call.Parent) {
		return call.Parent
	}
	declaration := call.Parent
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	block := declaration.Parent.Parent.Parent
	if !ast.IsBlock(block) {
		return nil
	}
	var container *ast.Node
	for _, use := range coresyntaxast.ReferencesOf(declaration.Name(), block, typeChecker) {
		parent := use.Parent
		if checksListSize(use) || appendsItem(use) {
			continue
		}
		if container != nil {
			return nil
		}
		container = parent
	}
	return container
}

func listKeyContextReason(call *ast.Node, typeChecker *checker.Checker) string {
	const indexed = "The receiving component reads this array by index inside individually keyed elements."
	const wrapped = "The receiving component wraps each item in its own keyed element."
	if mappedIntoKeyedSlots(call, typeChecker) {
		return indexed
	}
	if container := mappedListUse(call, typeChecker); container != nil {
		if ast.IsPropertyAssignment(container) && groupedCellsHaveKeys(container, typeChecker) {
			return wrapped
		}
		uses := receivingPropUses(container, typeChecker)
		if len(uses) > 0 && !slices.ContainsFunc(uses, func(use *ast.Node) bool { return !isKeyedSlot(use, typeChecker) }) {
			return indexed
		}
	}
	if everyConsumerWrapsItems(call, typeChecker) {
		return "Every consumer of this array wraps each item in its own keyed element."
	}
	if readOnlyByIndex(call, typeChecker) {
		return "This array is only read one element at a time, so React never receives its elements as siblings."
	}
	if isAutosuggestData(call, typeChecker) {
		return "react-autosuggest takes these as suggestion data and renders each one inside its own keyed item."
	}
	if reducesToPair(call) {
		return "The reducer combines the items into one fragment with separate children."
	}
	return ""
}

func mappedItemParameter(mapper *ast.Node) *ast.Node {
	if mapper == nil {
		return nil
	}
	parameters := tsx.Parameters(mapper)
	// A third or rest parameter exposes the whole array inside the callback.
	if len(parameters) == 0 || len(parameters) > 2 {
		return nil
	}
	for _, parameter := range parameters {
		if !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return nil
		}
	}
	return parameters[0].Name()
}

func wrapsEachItem(mapper *ast.Node, typeChecker *checker.Checker) bool {
	item := mappedItemParameter(mapper)
	if item == nil {
		return false
	}
	returned := returnedFrom(mapper)
	if len(returned) != 1 {
		return false
	}
	wrapper := returned[0]
	if !ast.IsJsxElement(wrapper) || !hasExplicitKey(wrapper, typeChecker) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(item, mapper, typeChecker)
	return singleWrappedChild(uses, wrapper)
}

func inlineMapper(call *ast.Node) *ast.Node {
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Name().Text() != "map" {
		return nil
	}
	args := tsx.Arguments(call)
	if len(args) == 0 || !ast.IsArrowFunction(args[0]) {
		return nil
	}
	return args[0]
}

// A component may be exposed as a member of an object, as in `<Menu.Sub>`.
func componentSymbol(tag *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	symbol := dealiased(typeChecker.GetSymbolAtLocation(tag), typeChecker)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return symbol
	}
	member := symbol.Declarations[0]
	if !ast.IsPropertyAssignment(member) || !ast.IsIdentifier(member.Initializer()) {
		return symbol
	}
	return dealiased(typeChecker.GetSymbolAtLocation(member.Initializer()), typeChecker)
}

func dealiased(symbol *ast.Symbol, typeChecker *checker.Checker) *ast.Symbol {
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return typeChecker.GetAliasedSymbol(symbol)
	}
	return symbol
}

func receivingPropUses(container *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	if container == nil || !ast.IsJsxExpression(container) || !ast.IsJsxAttribute(container.Parent) {
		return nil
	}
	attribute := container.Parent
	prop := attribute.Name()
	tag := attribute.Parent.Parent.TagName()
	symbol := componentSymbol(tag, typeChecker)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	component := symbol.Declarations[0]
	if ast.IsVariableDeclaration(component) && coresyntaxast.IsConstDeclaration(component) && component.Initializer() != nil && ast.IsArrowFunction(component.Initializer()) {
		component = component.Initializer()
	} else if ast.IsExportAssignment(component) && ast.IsArrowFunction(component.Expression()) {
		component = component.Expression()
	} else if !ast.IsFunctionDeclaration(component) {
		return nil
	}
	parameters := tsx.Parameters(component)
	if len(parameters) == 0 || !ast.IsIdentifier(prop) {
		return nil
	}
	if ast.IsFunctionDeclaration(component) && ast.GetSourceFileOfNode(component).Identifiers["arguments"] != "" && component.ForEachChild(readsArguments) {
		return nil
	}
	if ast.IsIdentifier(parameters[0].Name()) {
		uses, _ := fieldReads(component, parameters[0].Name(), prop.Text(), typeChecker)
		return uses
	}
	if !ast.IsObjectBindingPattern(parameters[0].Name()) {
		return nil
	}
	var name *ast.Node
	for _, binding := range parameters[0].Name().Elements() {
		if !ast.IsIdentifier(binding.Name()) || binding.AsBindingElement().PropertyName != nil || binding.AsBindingElement().DotDotDotToken != nil {
			return nil
		}
		if binding.Name().Text() == prop.Text() {
			name = binding.Name()
		}
	}
	if name == nil {
		return nil
	}
	return coresyntaxast.ReferencesOf(name, component, typeChecker)
}

func onlyKeyedSlots(callback *ast.Node, field string, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(callback)
	if len(parameters) != 1 || !ast.IsIdentifier(parameters[0].Name()) || parameters[0].AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	found := false
	for _, use := range coresyntaxast.ReferencesOf(parameters[0].Name(), callback, typeChecker) {
		access := use.Parent
		if !ast.IsPropertyAccessExpression(access) || access.Expression() != use {
			return false
		}
		if access.Name().Text() == field {
			if !isKeyedSlot(access, typeChecker) {
				return false
			}
			found = true
		}
	}
	return found
}

func isKeyedSlot(access *ast.Node, typeChecker *checker.Checker) bool {
	index := access.Parent
	if !ast.IsElementAccessExpression(index) || index.Expression() != access {
		return false
	}
	container := index.Parent
	if ast.IsBinaryExpression(container) && container.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken {
		container = container.Parent
	}
	if !ast.IsJsxExpression(container) || container.AsJsxExpression().DotDotDotToken != nil {
		return false
	}
	for parent := container.Parent; ast.IsJsxElement(parent); parent = parent.Parent {
		if hasExplicitKey(parent, typeChecker) {
			return true
		}
	}
	return false
}

func hasExplicitKey(element *ast.Node, typeChecker *checker.Checker) bool {
	for _, attribute := range jsxAttributes(element) {
		if explicitKey(attribute, typeChecker) {
			return true
		}
	}
	return false
}

func usesInfernoJSX(context *rule.Context) bool {
	if context.Program == nil || context.Program.Options == nil {
		return false
	}
	options := context.Program.Options
	if options.Jsx != core.JsxEmitPreserve || options.JsxImportSource != "" || options.JsxFactory != "" || !slices.Contains(options.Types, "inferno") {
		return false
	}
	file := context.File
	if ast.GetPragmaFromSourceFile(file, "jsx") != nil || ast.GetPragmaFromSourceFile(file, "jsximportsource") != nil ||
		ast.GetPragmaFromSourceFile(file, "jsxruntime") != nil {
		return false
	}
	if _, keyed := rendererImports(file); keyed {
		return false
	}
	for _, dependency := range file.Imports() {
		if dependency.Text() != "inferno" || !ast.IsImportDeclaration(dependency.Parent) {
			continue
		}
		clause := dependency.Parent.AsImportDeclaration().ImportClause
		if clause == nil || clause.IsTypeOnly() {
			continue
		}
		names := clause.AsImportClause().NamedBindings
		if names != nil && ast.IsNamedImports(names) && slices.ContainsFunc(names.Elements(), func(name *ast.Node) bool {
			return !name.IsTypeOnly() && name.PropertyNameOrName().Text() == "Component"
		}) {
			return true
		}
	}
	return false
}

func importsRuntimeValue(statement *ast.Node) bool {
	if !ast.IsImportDeclaration(statement) {
		return false
	}
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil || clause.IsTypeOnly() {
		return false
	}
	names := clause.AsImportClause().NamedBindings
	if clause.Name() != nil || names != nil && ast.IsNamespaceImport(names) {
		return true
	}
	return names != nil && slices.ContainsFunc(names.Elements(), func(name *ast.Node) bool { return !name.IsTypeOnly() })
}

// An explicit JSX source wins. Otherwise require a Preact value import and
// keep the existing React wording in mixed-runtime files.
func usesPreactJSX(context *rule.Context, project string) bool {
	file := context.File
	if runtime := ast.GetJSXImplicitImportBase(&core.CompilerOptions{JsxImportSource: project}, file); runtime != "" {
		return runtime == "preact"
	}
	factory := ast.GetPragmaArgument(ast.GetPragmaFromSourceFile(file, "jsx"), "factory")
	if factory == "" && context.Program != nil && context.Program.Options != nil {
		factory = context.Program.Options.JsxFactory
	}
	if factory != "" && factory != "h" && factory != "preact.h" {
		return false
	}
	preact := false
	for _, dependency := range file.Imports() {
		root, _, _ := strings.Cut(dependency.Text(), "/")
		switch root {
		case "react", "react-dom", "react-native":
			return false
		case "preact", "preact-i18n", "preact-router":
			preact = preact || importsRuntimeValue(dependency.Parent)
		}
	}
	return preact
}

func listKeyMessage(fragment, neutral bool) string {
	if neutral {
		if fragment {
			return "The shorthand `<>...</>` cannot carry a key. Keys on its children do not identify the whole list item. Give each item a single root with a stable `key` from the item."
		}
		return "This list item has no `key` prop. If the list is reordered, state can move to the wrong item. Add a stable `key` from the item."
	}
	if fragment {
		return "This list item is a `<>...</>` fragment, which cannot take a key, so React cannot tell the items apart when the list changes. Use `<Fragment key={...}>` instead."
	}
	return "This list item has no `key` prop, so React cannot tell the items apart and can reuse the wrong state or DOM when the list changes. Add a stable `key` from the item."
}

// unreconciledReason explains why no list of this file is reconciled between renders, or returns "".
func unreconciledReason(context *rule.Context, project string) string {
	if reason := jsxruntime.ForeignReason(context, project); reason != "" {
		return reason
	}
	options := jsxruntime.Options(context)
	switch {
	case usesStringRenderedFactory(context, options):
		return "This file's JSX factory renders to strings, so no list is reconciled."
	case usesAlternativeClassicFactory(context, options):
		return "This package compiles its JSX with `" + options.JsxFactory + "`, which does not create React elements."
	}
	if module := otherVirtualDOMFactory(context.File, options); module != "" {
		return "This file compiles its JSX with a factory from `" + module + "`, which does not create React elements and compares a list without keys item by item."
	}
	switch {
	case project == "" || isClientComponent(context.File):
		return ""
	}
	if _, keyed := rendererImports(context.File); !keyed && wrapsHonoRuntime(context, project) {
		return "This file's JSX runtime wraps Hono's, which renders to strings, so no list is reconciled."
	}
	return ""
}

func checkListKeys(context *rule.Context, file, project string, findings *[]*rule.Finding) {
	var neutral, checkedRuntime, emailPreview bool
	var vueOptions, vueProjectOpts *ast.Node
	var runtimeReason string
	reported := make(map[*ast.Node]int)
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := coresyntaxast.WithoutParentheses(tsx.Unreparse(node.Expression()))
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "map" {
			return false
		}
		receiver := tsx.Unreparse(callee.Expression())
		if isReactChildrenHelper(receiver) || !mayBeArray(receiver, context.Checker) {
			return false
		}
		arguments := tsx.Arguments(node)
		if len(arguments) == 0 {
			return false
		}
		callback := functionBodyOf(arguments[0], context.Checker)
		if callback == nil {
			return false
		}
		var reason string
		checkedConsumers := false
		for _, item := range returnedFrom(callback) {
			if !isJsxItem(item) || hasKeyOrSpread(item, context.Checker) {
				continue
			}
			// A callback declared in another file has offsets that mean nothing here, so point at the .map call.
			at := item
			if ast.GetSourceFileOfNode(item) != context.File {
				at = node
			}
			if !checkedRuntime {
				neutral = usesInfernoJSX(context) || usesPreactJSX(context, project)
				if !neutral {
					vueOptions, vueProjectOpts = resolveVueOptions(context, project)
					emailPreview = strings.Contains(context.Text, "PreviewProps") &&
						strings.Contains(context.Text, "@react-email/components") && !isClientComponent(context.File)
				}
				neutral = neutral || jsxruntime.CompilesForVue(context, project)
				runtimeReason = unreconciledReason(context, project)
				checkedRuntime = true
			}
			if vueOptions != nil && inVueRender(node, vueOptions) {
				return false
			}
			message := listKeyMessage(ast.IsJsxFragment(item), neutral)
			if ast.IsJsxFragment(item) && len(item.AsJsxFragment().Children.Nodes) == 0 {
				message = "This empty fragment creates an unkeyed list item. Return `null` instead if this branch should render nothing."
			}
			if !checkedConsumers {
				reason = listKeyContextReason(node, context.Checker)
				if reason == "" {
					reason = cardActionsReason(node, context)
				}
				checkedConsumers = true
			}
			itemReason := reason
			switch {
			case runtimeReason != "":
				itemReason = runtimeReason
			case itemReason == "" && at == item && followsNeverCheck(item):
				itemReason = "An assignment to `never` shows the compiler proves this branch cannot run."
			}
			if emailPreview && itemReason == "" && at == item && staticEmailRow(context, node, item) {
				message = "This React Email list item has no `key` prop. A stable key from the item can prevent warnings in the template preview."
				itemReason = "This row is part of a React Email template. A delivered email does not reconcile list items."
			}
			if itemReason == "" && vueProjectOpts != nil && inVueRender(node, vueProjectOpts) {
				itemReason = "This Vue Options API render function runs in a Vue project with no React dependency, so React's reconciliation claim does not apply."
			}
			finding := coreresource.FindingAt(context.File, file, at, "react-list-missing-key", message)
			if itemReason != "" {
				finding.Set("contextualReason", itemReason)
			}
			// A shared renderer has one local edit site. Keep a normal warning if
			// any caller uses the items without a keyed wrapper.
			if previous, seen := reported[item]; seen {
				if itemReason == "" {
					(*findings)[previous] = finding
				}
				continue
			}
			if at == item {
				reported[item] = len(*findings)
			}
			*findings = append(*findings, finding)
		}
		return false
	}, nil)
}

// A @jsxImportSource pragma wins over the project setting, and either can name a runtime without keys.
func usesKeylessJsx(sourceFile *ast.SourceFile, projectJsxImportSource string) bool {
	runtime := jsxImportSource(sourceFile, projectJsxImportSource)
	return (runtime != "" && keylessJsxModules.Test(runtime)) || importsKeylessJsx(sourceFile)
}

func jsxImportSource(file *ast.SourceFile, project string) string {
	if pragma := ast.GetPragmaFromSourceFile(file, "jsximportsource"); pragma != nil {
		return ast.GetPragmaArgument(pragma, "factory")
	}
	// The bundled compiler only separates pragma arguments on ASCII spaces
	// and tabs. Keep JavaScript whitespace support in leading block comments.
	text := file.Text()
	for comment := range scanner.GetLeadingCommentRanges(nil, text, 0) {
		if comment.Kind != ast.KindMultiLineCommentTrivia {
			continue
		}
		body := strings.TrimLeft(text[comment.Pos():comment.End()], "/* \t\r\n")
		if !strings.HasPrefix(body, "@jsxImportSource") {
			continue
		}
		fields := strings.Fields(strings.TrimSuffix(body, "*/"))
		if len(fields) >= 2 && fields[0] == "@jsxImportSource" {
			project = fields[1]
		}
	}
	return project
}

func importsKeylessJsx(sourceFile *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) && ast.IsStringLiteral(statement.ModuleSpecifier()) &&
			keylessJsxModules.Test(statement.ModuleSpecifier().Text()) && importsRuntimeValue(statement) {
			return true
		}
	}
	return false
}

func isClientComponent(sourceFile *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		expression := tsx.Unreparse(statement.Expression())
		if !ast.IsStringLiteral(expression) {
			return false
		}
		if expression.Text() == clientDirective {
			return true
		}
	}
	return false
}

// A parameter or variable named process is not Node's global; the global is declared only in declaration files.
func isLocalBinding(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return true
		}
	}
	return false
}

func isProcessEnv(expression *ast.Node, typeChecker *checker.Checker) bool {
	target := coresyntaxast.WithoutParentheses(tsx.Unreparse(expression))
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(target); name != "env" {
		return false
	}
	owner := coresyntaxast.WithoutParentheses(tsx.Unreparse(target.Expression()))
	return ast.IsIdentifier(owner) && owner.Text() == "process" && !isLocalBinding(owner, typeChecker)
}

type environmentRead struct {
	// Undefined for a computed key, which Next.js cannot inline whatever the name.
	name *string
	at   *ast.Node
}

func environmentReadsIn(node *ast.Node, typeChecker *checker.Checker) []environmentRead {
	if parent := tsx.Parent(node); parent != nil && ast.IsBinaryExpression(parent) &&
		tsx.Unreparse(parent.AsBinaryExpression().Left) == node && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return nil
	}
	if ast.IsPropertyAccessExpression(node) && isProcessEnv(node.Expression(), typeChecker) {
		name := node.Name().Text()
		return []environmentRead{{name: &name, at: node}}
	}
	if ast.IsElementAccessExpression(node) && isProcessEnv(node.Expression(), typeChecker) {
		key := coresyntaxast.WithoutParentheses(tsx.Unreparse(node.AsElementAccessExpression().ArgumentExpression))
		read := environmentRead{at: node}
		if ast.IsStringLiteralLike(key) {
			name := key.Text()
			read.name = &name
		}
		return []environmentRead{read}
	}
	// const { API_SECRET } = process.env reads each listed name.
	var reads []environmentRead
	if ast.IsVariableDeclaration(node) && ast.IsObjectBindingPattern(node.Name()) && node.Initializer() != nil {
		if !isProcessEnv(node.Initializer(), typeChecker) {
			return nil
		}
		for _, element := range node.Name().Elements() {
			binding := element.AsBindingElement()
			if binding.DotDotDotToken != nil {
				continue
			}
			key := binding.PropertyName
			if key == nil {
				key = element.Name()
			}
			read := environmentRead{at: element}
			if ast.IsIdentifier(key) || ast.IsStringLiteralLike(key) {
				name := key.Text()
				read.name = &name
			}
			reads = append(reads, read)
		}
	}
	return reads
}

func isServerTypeofCheck(operand *ast.Node, typeChecker *checker.Checker) bool {
	target := sharedmisc.UnwrapExpression(operand)
	if !ast.IsTypeOfExpression(target) {
		return false
	}
	subject := sharedmisc.UnwrapExpression(target.Expression())
	// A parameter or variable named window is not the browser global, so a typeof check on it says nothing.
	return ast.IsIdentifier(subject) && (subject.Text() == "window" || subject.Text() == "document") &&
		!isLocalBinding(subject, typeChecker)
}

func isUndefinedLiteral(operand *ast.Node) bool {
	target := sharedmisc.UnwrapExpression(operand)
	return ast.IsStringLiteralLike(target) && target.Text() == "undefined"
}

func flipped(branch serverBranch) serverBranch {
	if branch == "" {
		return ""
	}
	if branch == whenTrue {
		return whenFalse
	}
	return whenTrue
}

// Which branch of condition only runs on the server (typeof window === 'undefined' is true there, !== is false).
func serverBranchOf(condition *ast.Node, typeChecker *checker.Checker, isWithinAssertion bool) serverBranch {
	condition = tsx.Unreparse(condition)
	target := sharedmisc.UnwrapExpression(condition)
	// The isServer name alone is weak evidence, so an asserted flag does not get the benefit of it.
	isAsserted := isWithinAssertion || target != coresyntaxast.WithoutParentheses(condition)
	if ast.IsPrefixUnaryExpression(target) && target.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		return flipped(serverBranchOf(target.AsPrefixUnaryExpression().Operand, typeChecker, isAsserted))
	}
	if ast.IsBinaryExpression(target) {
		binary := target.AsBinaryExpression()
		comparesTypeof := (isServerTypeofCheck(binary.Left, typeChecker) && isUndefinedLiteral(binary.Right)) ||
			(isServerTypeofCheck(binary.Right, typeChecker) && isUndefinedLiteral(binary.Left))
		if !comparesTypeof {
			return ""
		}
		switch binary.OperatorToken.Kind {
		case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken:
			return whenTrue
		case ast.KindExclamationEqualsEqualsToken, ast.KindExclamationEqualsToken:
			return whenFalse
		}
		return ""
	}
	flag := target
	if ast.IsPropertyAccessExpression(target) {
		flag = target.Name()
	}
	isServerFlag := !isAsserted && ast.IsIdentifier(flag) && flag.Text() == "isServer"
	if isServerFlag || tsx.Text(ast.GetSourceFileOfNode(target), target) == "import.meta.env.SSR" {
		return whenTrue
	}
	return ""
}

func branchTaken(ancestor, child *ast.Node) (*ast.Node, serverBranch) {
	if ast.IsIfStatement(ancestor) {
		branch := ancestor.AsIfStatement()
		if child == branch.ThenStatement {
			return branch.Expression, whenTrue
		}
		if child == branch.ElseStatement {
			return branch.Expression, whenFalse
		}
	}
	if ast.IsConditionalExpression(ancestor) {
		conditional := ancestor.AsConditionalExpression()
		if child == tsx.Unreparse(conditional.WhenTrue) {
			return conditional.Condition, whenTrue
		}
		if child == tsx.Unreparse(conditional.WhenFalse) {
			return conditional.Condition, whenFalse
		}
	}
	if ast.IsBinaryExpression(ancestor) && child == tsx.Unreparse(ancestor.AsBinaryExpression().Right) {
		binary := ancestor.AsBinaryExpression()
		switch binary.OperatorToken.Kind {
		case ast.KindAmpersandAmpersandToken:
			return binary.Left, whenTrue
		case ast.KindBarBarToken:
			return binary.Left, whenFalse
		}
	}
	return nil, ""
}

// Server-only branches legitimately read secrets; the other branch of the same guard runs in the browser.
func isGuardedForServer(node *ast.Node, typeChecker *checker.Checker) bool {
	child := node
	for ancestor := tsx.Parent(node); ancestor != nil; ancestor = tsx.Parent(ancestor) {
		condition, branch := branchTaken(ancestor, child)
		if condition != nil && serverBranchOf(condition, typeChecker, false) == branch {
			return true
		}
		child = ancestor
	}
	return false
}

// isPlainNestedAccess reports whether node is `a.b.c` shaped, with no `?.` in its last two steps.
func isPlainNestedAccess(node *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(node) || node.AsPropertyAccessExpression().QuestionDotToken != nil {
		return false
	}
	receiver := tsx.Unreparse(node.Expression())
	return ast.IsPropertyAccessExpression(receiver) && receiver.AsPropertyAccessExpression().QuestionDotToken == nil
}

func checkClientEnvironment(context *rule.Context, file string, findings *[]*rule.Finding) {
	if !isClientComponent(context.File) || !strings.Contains(context.Text, "process") {
		return
	}
	var published *jskit.Set[string]
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		for _, read := range environmentReadsIn(node, context.Checker) {
			if read.name != nil && browserSafeEnvironmentName.Test(*read.name) {
				continue
			}
			if isGuardedForServer(read.at, context.Checker) {
				continue
			}
			if read.name != nil && isPlainNestedAccess(read.at) {
				if published == nil {
					published = loggerconfig.NextPublishedEnvKeys(context.FS(), context.FileName())
				}
				if published.Has(*read.name) {
					continue
				}
			}
			message := "`process.env` is read with a computed key in a 'use client' file, and Next.js inlines only literal NEXT_PUBLIC_ names into the browser bundle, so the value is unavailable there by default. Read it on the server and pass only a non-sensitive derived value to the Client Component, never the raw value."
			if read.name != nil {
				message = "`process.env." + *read.name + "` is read in a 'use client' file, but Next.js only exposes variables prefixed with NEXT_PUBLIC_ to the browser by default, so it is unavailable there unless the env option in next.config.js publishes it. Read it on the server and pass only a non-sensitive derived value to the Client Component, never the raw value. Rename it with the NEXT_PUBLIC_ prefix only if it is safe to publish."
			}
			*findings = append(*findings, coreresource.FindingAt(context.File, file, read.at, "next-server-env-in-client", message))
		}
		return false
	}, nil)
}

func checkReactBugs(context *rule.Context, file string, projectJsxImportSource string) []*rule.Finding {
	if coreresource.IsIgnoredSource(context.FS(), context.File, file) {
		return nil
	}
	var findings []*rule.Finding
	checkClientEnvironment(context, file, &findings)
	findings = append(findings, coresignal.CheckSignalEffects(context, file)...)
	findings = append(findings, coresignal.CheckSignalMutations(context, file)...)
	isScript := scriptFile.Test(file) && strings.Contains(context.Text, ".map(")
	mentionsReact := strings.Contains(context.Text, "react") || jsxFile.Test(file) || isScript
	if !mentionsReact {
		return findings
	}
	const insertionEffect = "useInsertionEffect"
	var renderEffects []*ast.Node
	isReactSource := strings.Contains(context.Text, "useEffect") || strings.Contains(context.Text, "useLayoutEffect") || strings.Contains(context.Text, insertionEffect)
	if isReactSource {
		relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
			hook := corejsonworking.ReactCallName(node, context.Checker)
			if hook == "" {
				return false
			}
			if collections.REACT_EFFECTS.Has(hook) {
				renderEffects = append(renderEffects, node)
			} else if hook != insertionEffect {
				return false
			}
			checkAsyncEffect(node, context, file, &findings)
			return false
		}, nil)
	}
	checkEffectLoops(renderEffects, context, file, &findings)
	if strings.Contains(context.Text, "useState") {
		checkStateMutations(context, file, &findings)
	}
	// Plain .js files are parsed with JSX too, so components in them need the same check.
	if fileWithJsx.Test(file) && !usesKeylessJsx(context.File, projectJsxImportSource) && !usesAlternativeJSXRenderer(context, projectJsxImportSource) {
		checkListKeys(context, file, projectJsxImportSource, &findings)
	}
	return findings
}
