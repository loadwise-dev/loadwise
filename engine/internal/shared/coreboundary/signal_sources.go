// Port of lib/reliability/signal-sources.ts.
// Where a Solid, Angular, Vue or Svelte reactive value comes from, so the signal rules can tell a reactive read from an
// ordinary call or property access. Each source is recognised by its import, or for Svelte runes by the rune call in a
// rune-enabled file, never by name alone.
package coreboundary

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

type SignalFramework string

const (
	SignalFrameworkAngular SignalFramework = "angular"
	SignalFrameworkSolid   SignalFramework = "solid"
	SignalFrameworkSvelte  SignalFramework = "svelte"
	SignalFrameworkVue     SignalFramework = "vue"
)

var SOLID_MODULES = []string{"solid-js"}

// Svelte 5 compiles runes in components (whose script Loadwise reads as `X.svelte.loadwise-script.ts`) and in
// `.svelte.js`/`.svelte.ts` modules.
var runeFile = jsre.MustCompile(`\.svelte(?:\.loadwise-script)?\.[cm]?[jt]sx?$`, "i")
var angularSignalFactories = map[string]bool{"signal": true, "computed": true, "linkedSignal": true, "input": true, "model": true}
var vueRefFactories = []string{"ref", "shallowRef", "computed", "customRef", "toRef"}
var vueReactiveFactories = []string{"reactive", "shallowReactive"}
var svelteReactiveRunes = map[string]bool{"$state": true, "$state.raw": true, "$derived": true, "$derived.by": true}

// Array, Map and Set methods that change the collection they are called on.
var MutatingMethods = jskit.NewSet(
	"push",
	"pop",
	"shift",
	"unshift",
	"splice",
	"sort",
	"reverse",
	"fill",
	"copyWithin",
	"set",
	"add",
	"delete",
	"clear",
)

// IsRuneFile ports isRuneFile.
func IsRuneFile(file string) bool {
	return runeFile.Test(file)
}

// DeclarationOf ports declarationOf; nil when undefined.
func DeclarationOf(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	return firstDeclaration(symbol)
}

// The call a variable or class field is initialised with: `items = signal([])`, `const count = ref(0)`.
// InitializerCall ports initializerCall; declaration may be nil; nil when undefined.
func InitializerCall(declaration *ast.Node) *ast.Node {
	if declaration == nil || !(ast.IsVariableDeclaration(declaration) || ast.IsPropertyDeclaration(declaration)) {
		return nil
	}
	if declaration.Initializer() == nil {
		return nil
	}
	initializer := skipOuterExpressions(declaration.Initializer())
	if ast.IsCallExpression(initializer) {
		return initializer
	}
	return nil
}

// `$state`, `$state.raw`, `$derived.by`: a rune is a global the project does not declare itself.
// RuneName ports runeName.
func RuneName(callee *ast.Node, typeChecker *checker.Checker) (string, bool) {
	target := skipOuterExpressions(callee)
	root := target
	if ast.IsPropertyAccessExpression(target) {
		root = expressionOf(target)
	}
	if !ast.IsIdentifier(root) || !strings.HasPrefix(root.Text(), "$") || !coresyntaxast.IsGlobalIdentifier(root, typeChecker) {
		return "", false
	}
	if ast.IsIdentifier(target) {
		return target.Text(), true
	}
	if ast.IsPropertyAccessExpression(target) {
		return root.Text() + "." + target.Name().Text(), true
	}
	return "", false
}

// The solid-js `createSignal` call a destructured name comes from, and its position: 0 is the getter, 1 the setter.
// SolidSignalBinding ports solidSignalBinding; declaration may be nil; nil when undefined.
func SolidSignalBinding(declaration *ast.Node, typeChecker *checker.Checker) *SolidSignalBindingResult {
	if declaration == nil || !ast.IsBindingElement(declaration) || !ast.IsArrayBindingPattern(tsx.Parent(declaration)) {
		return nil
	}
	pattern := tsx.Parent(declaration)
	call := InitializerCall(tsx.Parent(pattern))
	if call == nil {
		return nil
	}
	if name, ok := collections.ImportedName(expressionOf(call), typeChecker, SOLID_MODULES); !ok || name != "createSignal" {
		return nil
	}
	return &SolidSignalBindingResult{Call: call, Index: slices.Index(pattern.AsBindingPattern().Elements.Nodes, declaration), Pattern: pattern}
}

// SolidSignalBindingResult is the object solidSignalBinding returns.
type SolidSignalBindingResult struct {
	Call    *ast.Node
	Index   int
	Pattern *ast.Node
}

// A getter call: `count()` or `this.count()`, with no arguments.
// GetterCallee ports getterCallee; nil when undefined.
func GetterCallee(node *ast.Node) *ast.Node {
	if !ast.IsCallExpression(node) || len(tsx.Arguments(node)) > 0 {
		return nil
	}
	callee := skipOuterExpressions(expressionOf(node))
	if ast.IsIdentifier(callee) {
		return callee
	}
	if ast.IsPropertyAccessExpression(callee) && expressionOf(callee).Kind == ast.KindThisKeyword {
		return callee.Name()
	}
	return nil
}

func isSolidRead(node *ast.Node, typeChecker *checker.Checker) bool {
	callee := GetterCallee(node)
	if callee == nil || !ast.IsIdentifier(callee) {
		return false
	}
	declaration := DeclarationOf(callee, typeChecker)
	if binding := SolidSignalBinding(declaration, typeChecker); binding != nil && binding.Index == 0 {
		return true
	}
	call := InitializerCall(declaration)
	if call == nil {
		return false
	}
	name, ok := collections.ImportedName(expressionOf(call), typeChecker, SOLID_MODULES)
	return ok && name == "createMemo"
}

// The @angular/core factory behind a signal: `signal`, `computed`, `input` (also `input.required`).
// AngularFactory ports angularFactory; call may be nil.
func AngularFactory(call *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if call == nil {
		return "", false
	}
	callee := skipOuterExpressions(expressionOf(call))
	if direct, ok := collections.ImportedName(callee, typeChecker, collections.ANGULAR_MODULES); ok && direct != "" {
		return direct, true
	}
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "required" {
		return collections.ImportedName(expressionOf(callee), typeChecker, collections.ANGULAR_MODULES)
	}
	return "", false
}

// AngularSignalCall ports angularSignalCall; nil when undefined.
func AngularSignalCall(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := GetterCallee(node)
	if callee == nil {
		return nil
	}
	call := InitializerCall(DeclarationOf(callee, typeChecker))
	factory, ok := AngularFactory(call, typeChecker)
	if ok && factory != "" && angularSignalFactories[factory] {
		return call
	}
	return nil
}

// `count.value` on a ref, or `filters.page` / `filters[key]` on a reactive object.
func isVueRead(node *ast.Node, typeChecker *checker.Checker) bool {
	isAccess := ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)
	if !isAccess || !ast.IsIdentifier(expressionOf(node)) {
		return false
	}
	call := InitializerCall(DeclarationOf(expressionOf(node), typeChecker))
	if call == nil {
		return false
	}
	readsValue := ast.IsPropertyAccessExpression(node) && node.Name().Text() == "value"
	factories := vueReactiveFactories
	if readsValue {
		factories = append(slices.Clone(vueRefFactories), vueReactiveFactories...)
	}
	return slices.ContainsFunc(factories, func(factory string) bool {
		return collections.IsVueImport(expressionOf(call), typeChecker, factory)
	})
}

// A `count` variable or a `this.count` / `store.count` class field declared with a reactive rune.
func isSvelteRead(node *ast.Node, typeChecker *checker.Checker) bool {
	var declaration *ast.Node
	if ast.IsPropertyAccessExpression(node) {
		declaration = DeclarationOf(node.Name(), typeChecker)
		if declaration == nil || !ast.IsPropertyDeclaration(declaration) {
			return false
		}
	} else {
		// `typeof count` in a type runs nothing.
		if !ast.IsIdentifier(node) || ast.IsTypeQueryNode(tsx.Parent(node)) || ast.IsQualifiedName(tsx.Parent(node)) {
			return false
		}
		declaration = DeclarationOf(node, typeChecker)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Name() == node {
			return false
		}
	}
	call := InitializerCall(declaration)
	if call == nil {
		return false
	}
	runeText, ok := RuneName(expressionOf(call), typeChecker)
	return ok && runeText != "" && svelteReactiveRunes[runeText]
}

// propertyNameText returns false where the TS returns undefined.
func propertyNameText(name *ast.Node) (string, bool) {
	if ast.IsIdentifier(name) || ast.IsStringLiteral(name) {
		return name.Text(), true
	}
	return "", false
}

// A signal keeps the default reference equality unless its options may change it: options that only name the signal
// (`{ name }`, `{ debugName }`) keep it, while `equals: false`, a custom `equal`, a spread or a variable may not.
// equalityKey is "equal", "equals" or "hasChanged"; optionsIndex is the TS default parameter (1 when omitted).
func KeepsDefaultEquality(call *ast.Node, equalityKey string, typeChecker *checker.Checker, optionsIndex int) bool {
	arguments := tsx.Arguments(call)
	if optionsIndex >= len(arguments) {
		return true
	}
	options := skipOuterExpressions(arguments[optionsIndex])
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		nameNode := propertyNameOf(property)
		if nameNode == nil {
			return false
		}
		name, ok := propertyNameText(nameNode)
		if !ok {
			return false
		}
		if name != equalityKey {
			continue
		}
		if equalityKey != "equal" || !ast.IsPropertyAssignment(property) {
			return false
		}
		// Angular keeps its default comparator for undefined. Solid uses an explicitly undefined comparator as-is.
		value := skipOuterExpressions(property.Initializer())
		if !(ast.IsIdentifier(value) && value.Text() == "undefined" && coresyntaxast.IsGlobalIdentifier(value, typeChecker)) {
			return false
		}
	}
	return true
}

// The node is written or mutated rather than read for its value: `x.value = 1`, `count++`, `items.push(x)`.
func isWrittenInPlace(target *ast.Node) bool {
	parent := tsx.Parent(target)
	if ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == target {
		return coreresource.IsAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind)
	}
	if ast.IsPrefixUnaryExpression(parent) {
		operator := parent.AsPrefixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(parent) {
		operator := parent.AsPostfixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	return ast.IsDeleteExpression(parent)
}

// The node is written or mutated rather than read for its value: `x.value = 1`, `count++`, `items.push(x)`, or a
// deeper write through it such as `user.profile.name = name`.
func isWriteTarget(node *ast.Node) bool {
	if isWrittenInPlace(node) {
		return true
	}
	outermost := node
	for {
		parent := tsx.Parent(outermost)
		if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && expressionOf(parent) == outermost {
			outermost = parent
			continue
		}
		break
	}
	if outermost == node {
		return false
	}
	if isWrittenInPlace(outermost) {
		return true
	}
	call := tsx.Parent(outermost)
	return ast.IsCallExpression(call) &&
		expressionOf(call) == outermost &&
		ast.IsPropertyAccessExpression(outermost) &&
		MutatingMethods.Has(outermost.Name().Text())
}

// A read the framework tracks when it happens synchronously inside an effect.
// IsReactiveRead ports isReactiveRead.
func IsReactiveRead(node *ast.Node, framework SignalFramework, typeChecker *checker.Checker) bool {
	if isWriteTarget(node) {
		return false
	}
	if framework == SignalFrameworkSolid {
		return isSolidRead(node, typeChecker)
	}
	if framework == SignalFrameworkAngular {
		return AngularSignalCall(node, typeChecker) != nil
	}
	if framework == SignalFrameworkVue {
		return isVueRead(node, typeChecker)
	}
	return isSvelteRead(node, typeChecker)
}
