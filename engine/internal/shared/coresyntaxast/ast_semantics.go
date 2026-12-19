// Port of lib/shared/analysis/ast-semantics.ts.
package coresyntaxast

import (
	"math"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const (
	maxAliasDepth  = 8
	maxMemberDepth = 8
	maxSpreadDepth = 8
)

// MemberAccessResult is the `{ receiver, name }` of memberAccess.
type MemberAccessResult struct {
	Receiver *ast.Node
	Name     string
}

// ImportBindingOptions is the ImportBindingOptions of ast-semantics.ts. A nil pointer is the omitted field:
// IncludeNamespaceImports and AllowRequire only act when they are false.
type ImportBindingOptions struct {
	IncludeNamespaceImports *bool
	IncludeDefaultMembers   bool
	AllowRequire            *bool
}

// EffectivePropertyOptions is the options object of effectiveProperty. A nil ResolveSpread or Checker is the omitted
// field.
type EffectivePropertyOptions struct {
	GuardSpreadGetters bool
	// ResolveSpread may return any expression; the loop validates that it is an object literal.
	ResolveSpread func(expression *ast.Node) *ast.Node
	Checker       *checker.Checker
}

// numberOf is Number(text) for the text of a numeric literal; NaN where JavaScript gives NaN.
func numberOf(text string) float64 {
	number, ok := jskit.ToNumber(text)
	if !ok {
		return math.NaN()
	}
	return number
}

// numericKey is the property key a numeric literal stands for: `1_000`, `1e3` and `0x3e8` are all '1000'.
func numericKey(text string) string {
	return jskit.NumberToString(numberOf(strings.ReplaceAll(text, "_", "")))
}

// Both patterns use only ASCII classes spelled as Go reads them, no \s \w \b, `.` or lookaround.
var bigIntDigits = regexp.MustCompile(`(?i)^(?:[0-9]+|0x[0-9a-f]+|0o[0-7]+|0b[01]+)$`)
var decimalDigits = regexp.MustCompile(`^[0-9]+$`)

// bigIntString is String(BigInt(digits)) for digits the bigIntDigits pattern accepted.
func bigIntString(digits string) string {
	base := 0
	if decimalDigits.MatchString(digits) {
		base = 10
	}
	value, _ := new(big.Int).SetString(digits, base)
	return value.String()
}

// LiteralKey is literalKey of ast-semantics.ts. The second result is false where TypeScript returns undefined.
func LiteralKey(node *ast.Node) (string, bool) {
	switch {
	case ast.IsStringLiteralLike(node):
		return node.Text(), true
	case node.Kind == ast.KindNumericLiteral:
		return numericKey(node.Text()), true
	case node.Kind == ast.KindBigIntLiteral:
		digits := strings.TrimSuffix(strings.ReplaceAll(node.Text(), "_", ""), "n")
		// The AST can carry a partially typed literal in an editor buffer.
		if bigIntDigits.MatchString(digits) {
			return bigIntString(digits), true
		}
	case node.Kind == ast.KindPrefixUnaryExpression:
		prefix := node.AsPrefixUnaryExpression()
		operand := sharedmisc.UnwrapExpression(prefix.Operand)
		if operand.Kind == ast.KindNumericLiteral {
			if prefix.Operator == ast.KindPlusToken {
				return numericKey(operand.Text()), true
			}
			if prefix.Operator == ast.KindMinusToken {
				return jskit.NumberToString(-numberOf(numericKey(operand.Text()))), true
			}
		}
		if prefix.Operator == ast.KindMinusToken && operand.Kind == ast.KindBigIntLiteral {
			key, ok := LiteralKey(operand)
			if !ok || key == "0" {
				return key, ok
			}
			return "-" + key, true
		}
	}
	return "", false
}

// StaticPropertyName: `a`, `'a'`, `1_000`, `['a']` and `[`a`]`; false for private names and dynamic computed keys. A
// nil name is the omitted name; a nil typeChecker the omitted checker.
func StaticPropertyName(name *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if name == nil {
		return "", false
	}
	if name.Kind == ast.KindIdentifier {
		return name.Text(), true
	}
	if name.Kind == ast.KindComputedPropertyName {
		expression := sharedmisc.UnwrapExpression(name.Expression())
		if typeChecker != nil && expression.Kind == ast.KindIdentifier {
			if initializer := sharedmisc.ConstInitializer(expression, typeChecker); initializer != nil {
				return LiteralKey(initializer)
			}
		}
		return LiteralKey(expression)
	}
	return LiteralKey(name)
}

// StaticMemberName is `b` for `a.b`, `a['b']`, `a[`b`]`; '0' for `a[0]`. False for `a.#b`, `a[key]` and other nodes.
func StaticMemberName(expression *ast.Node) (string, bool) {
	if expression.Kind == ast.KindPropertyAccessExpression {
		if name := expression.Name(); name.Kind == ast.KindIdentifier {
			return name.Text(), true
		}
		return "", false
	}
	if expression.Kind == ast.KindElementAccessExpression {
		argument := expression.AsElementAccessExpression().ArgumentExpression
		if argument == nil {
			return "", false
		}
		return LiteralKey(sharedmisc.UnwrapExpression(argument))
	}
	return "", false
}

// MemberAccess is `a.b` and `a['b']`: the receiver a member is read from, and its name. The second result is false
// where TypeScript returns undefined.
func MemberAccess(node *ast.Node) (MemberAccessResult, bool) {
	if node.Kind != ast.KindPropertyAccessExpression && node.Kind != ast.KindElementAccessExpression {
		return MemberAccessResult{}, false
	}
	name, ok := StaticMemberName(node)
	if !ok {
		return MemberAccessResult{}, false
	}
	return MemberAccessResult{Receiver: tsx.Unreparse(node.Expression()), Name: name}, true
}

// IsUnshadowedGlobal: a local `const process`, a parameter `window` or `import Number from ...` shadows the global. Lib
// globals and names the program never declares (`undefined`, `process` without @types/node) do not.
func IsUnshadowedGlobal(node *ast.Node, name string, typeChecker *checker.Checker) bool {
	if node.Kind != ast.KindIdentifier || node.Text() != name || sharedmisc.IsPropertyNamePosition(node) {
		return false
	}
	symbol := sharedmisc.SymbolOf(node, typeChecker)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// DirectGetterValue is directGetterValue of ast-semantics.ts; nil where TypeScript returns undefined.
func DirectGetterValue(property *ast.Node) *ast.Node {
	if property.Kind != ast.KindGetAccessor {
		return nil
	}
	body := property.Body()
	if body == nil || len(body.Statements()) != 1 {
		return nil
	}
	onlyStatement := body.Statements()[0]
	if onlyStatement.Kind == ast.KindReturnStatement {
		return tsx.Unreparse(onlyStatement.Expression())
	}
	return nil
}

var identifiersByNameKey = rule.NewKey[map[*ast.Node]*jskit.Map[string, []*ast.Node]]("coresyntaxast.identifiers-by-name")

// fileIdentifiersByName is identifiersByName(file) of ast-const-references.ts with its per-file WeakMap: the cache
// lives in the checker's program, so each file is walked once. A checker the engine does not track (a test) gets no
// cache, with the same result.
func fileIdentifiersByName(typeChecker *checker.Checker, file *ast.Node) (byName *jskit.Map[string, []*ast.Node]) {
	defer func() {
		if recover() != nil {
			byName = sharedmisc.IdentifiersByName(file)
		}
	}()
	cache := identifiersByNameKey.InChecker(typeChecker, func() map[*ast.Node]*jskit.Map[string, []*ast.Node] {
		return map[*ast.Node]*jskit.Map[string, []*ast.Node]{}
	})
	if known, found := cache[file]; found {
		return known
	}
	byName = sharedmisc.IdentifiersByName(file)
	cache[file] = byName
	return byName
}

// ReferencesOf is every other identifier under scope that resolves to the same symbol as identifier, in source order.
// Rules ask once per declaration, so the file's cached name index replaces a walk of the whole scope on every call.
func ReferencesOf(identifier *ast.Node, scope *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return nil
	}
	sameName, _ := fileIdentifiersByName(typeChecker, ast.GetSourceFileOfNode(scope).AsNode()).Get(identifier.Text())
	var references []*ast.Node
	for _, node := range sameName {
		if node != identifier && node.Pos() >= scope.Pos() && node.End() <= scope.End() &&
			sharedmisc.ReferenceSymbol(node, typeChecker) == symbol {
			references = append(references, node)
		}
	}
	return references
}

// IsImmutableVariable is isImmutableVariable of ast-semantics.ts.
func IsImmutableVariable(declaration *ast.Node) bool {
	list := declaration.Parent
	if list.Kind != ast.KindVariableDeclarationList {
		return false
	}
	flags := list.Flags & ast.NodeFlagsBlockScoped
	return flags == ast.NodeFlagsConst || flags == ast.NodeFlagsUsing || flags == ast.NodeFlagsAwaitUsing
}

// moduleNamespaceBinding is `{ module: moduleName(specifier), exported: '*' }`.
func moduleNamespaceBinding(specifier string) *model.ModuleBinding {
	exported := "*"
	return &model.ModuleBinding{Module: securitybindings.ModuleName(specifier), Exported: &exported}
}

// ResolveRequiredModule is resolveRequiredModule of ast-semantics.ts; nil where TypeScript returns undefined.
func ResolveRequiredModule(node *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	if node.Kind != ast.KindCallExpression || !IsUnshadowedGlobal(tsx.Unreparse(node.Expression()), "require", typeChecker) {
		return nil
	}
	arguments := tsx.Arguments(node)
	if len(arguments) != 1 {
		return nil
	}
	specifier := tsx.Unreparse(arguments[0])
	if !ast.IsStringLiteralLike(specifier) {
		return nil
	}
	return moduleNamespaceBinding(specifier.Text())
}

// ResolveDynamicImport: `await import('x')` resolves to the module namespace, like `import * as x from 'x'`.
func ResolveDynamicImport(node *ast.Node) *model.ModuleBinding {
	if node.Kind != ast.KindAwaitExpression {
		return nil
	}
	load := sharedmisc.UnwrapExpression(node.Expression())
	if load.Kind != ast.KindCallExpression || tsx.Unreparse(load.Expression()).Kind != ast.KindImportKeyword {
		return nil
	}
	arguments := tsx.Arguments(load)
	if len(arguments) != 1 || !ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) {
		return nil
	}
	return moduleNamespaceBinding(tsx.Unreparse(arguments[0]).Text())
}

// withNamespaceImports is `{ ...options, includeNamespaceImports: true }` when the namespace imports are excluded.
func withNamespaceImports(options ImportBindingOptions) ImportBindingOptions {
	if options.IncludeNamespaceImports != nil && !*options.IncludeNamespaceImports {
		included := true
		options.IncludeNamespaceImports = &included
	}
	return options
}

// memberBinding: some driver packages expose their named exports on the default module object too.
func memberBinding(owner *model.ModuleBinding, member string, hasMember bool, options ImportBindingOptions) *model.ModuleBinding {
	if owner == nil || !hasMember || owner.Exported == nil {
		return nil
	}
	if *owner.Exported == "*" || (*owner.Exported == "default" && options.IncludeDefaultMembers) {
		return &model.ModuleBinding{Module: owner.Module, Exported: &member}
	}
	return nil
}

func valueBinding(expression *ast.Node, typeChecker *checker.Checker, seen *jskit.Set[*ast.Node], options ImportBindingOptions, memberDepth int) *model.ModuleBinding {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return nil
	}
	if value.Kind == ast.KindIdentifier {
		return aliasBinding(value, typeChecker, seen, options)
	}
	if value.Kind == ast.KindPropertyAccessExpression || value.Kind == ast.KindElementAccessExpression {
		if memberDepth >= maxMemberDepth {
			return nil
		}
		owner := valueBinding(value.Expression(), typeChecker, seen, withNamespaceImports(options), memberDepth+1)
		member, hasMember := StaticMemberName(value)
		return memberBinding(owner, member, hasMember, options)
	}
	if binding := ResolveDynamicImport(value); binding != nil {
		return binding
	}
	if options.AllowRequire != nil && !*options.AllowRequire {
		return nil
	}
	return ResolveRequiredModule(value, typeChecker)
}

func aliasBinding(identifier *ast.Node, typeChecker *checker.Checker, seen *jskit.Set[*ast.Node], options ImportBindingOptions) *model.ModuleBinding {
	symbol := sharedmisc.SymbolOf(identifier, typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if options.AllowRequire != nil && !*options.AllowRequire && declaration.Kind == ast.KindImportEqualsDeclaration {
		return nil
	}
	if declaration.Kind == ast.KindNamespaceImport && options.IncludeNamespaceImports != nil && !*options.IncludeNamespaceImports {
		return nil
	}
	switch declaration.Kind {
	case ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport, ast.KindImportEqualsDeclaration:
		return securitybindings.ImportedFrom(identifier, typeChecker)
	}
	if seen.Has(declaration) || seen.Len() >= maxAliasDepth {
		return nil
	}
	seen.Add(declaration)
	if declaration.Kind == ast.KindVariableDeclaration {
		if !IsImmutableVariable(declaration) {
			return nil
		}
		return valueBinding(declaration.Initializer(), typeChecker, seen, options, 0)
	}
	if declaration.Kind != ast.KindBindingElement || declaration.AsBindingElement().DotDotDotToken != nil ||
		declaration.Initializer() != nil || declaration.Parent.Kind != ast.KindObjectBindingPattern {
		return nil
	}
	variable := declaration.Parent.Parent
	if variable.Kind != ast.KindVariableDeclaration || !IsImmutableVariable(variable) {
		return nil
	}
	var member string
	hasMember := false
	if propertyName := declaration.PropertyName(); propertyName != nil {
		member, hasMember = StaticPropertyName(propertyName, nil)
	} else if name := declaration.Name(); name.Kind == ast.KindIdentifier {
		member, hasMember = name.Text(), true
	}
	if !hasMember {
		return nil
	}
	owner := valueBinding(variable.Initializer(), typeChecker, seen, withNamespaceImports(options), 0)
	return memberBinding(owner, member, true, options)
}

// ResolveImportedBinding is the module export an identifier stands for, through imports, requires and immutable
// aliases: `const P = Pool` and `const { Pool } = pg` (with `pg` a namespace or required module) both give
// { module: 'pg', exported: 'Pool' }. Disable require resolution when export names depend on ESM interop. Excluding
// namespace imports affects bare module references while leaving their named members resolvable. A nil options is
// the omitted argument.
func ResolveImportedBinding(identifier *ast.Node, typeChecker *checker.Checker, options *ImportBindingOptions) *model.ModuleBinding {
	if identifier.Kind != ast.KindIdentifier {
		return nil
	}
	var resolved ImportBindingOptions
	if options != nil {
		resolved = *options
	}
	return aliasBinding(identifier, typeChecker, jskit.NewSet[*ast.Node](), resolved)
}

// astSemanticsIsFunctionWithBody is isFunctionWithBody of ast-semantics.ts.
func astSemanticsIsFunctionWithBody(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindFunctionDeclaration, ast.KindFunctionExpression, ast.KindArrowFunction, ast.KindMethodDeclaration,
		ast.KindGetAccessor, ast.KindSetAccessor, ast.KindConstructor:
		return true
	}
	return false
}

// asteriskToken is node.asteriskToken of a function-like node; nil for the kinds that have none.
func asteriskToken(node *ast.Node) *ast.Node {
	switch node.Kind {
	case ast.KindFunctionDeclaration:
		return node.AsFunctionDeclaration().AsteriskToken
	case ast.KindFunctionExpression:
		return node.AsFunctionExpression().AsteriskToken
	case ast.KindMethodDeclaration:
		return node.AsMethodDeclaration().AsteriskToken
	}
	return nil
}

// ImmediateInvocation: a directly invoked expression can be wrapped in parentheses and erased type syntax. Nil where
// TypeScript returns undefined.
func ImmediateInvocation(node *ast.Node) *ast.Node {
	if node.Kind != ast.KindFunctionExpression && node.Kind != ast.KindArrowFunction && node.Kind != ast.KindClassExpression {
		return nil
	}
	callee := node
	for callee.Parent != nil && sharedmisc.UnwrapExpression(callee.Parent) == node {
		callee = callee.Parent
	}
	parent := callee.Parent
	if parent == nil {
		return nil
	}
	if parent.Kind == ast.KindCallExpression && node.Kind != ast.KindClassExpression && parent.Expression() == callee {
		return parent
	}
	if parent.Kind == ast.KindNewExpression && parent.Expression() == callee &&
		(node.Kind == ast.KindClassExpression ||
			(node.Kind == ast.KindFunctionExpression && asteriskToken(node) == nil && !IsAsyncFunction(node))) {
		return parent
	}
	return nil
}

func functionInvocation(node *ast.Node) *ast.Node {
	if node.Kind == ast.KindConstructor {
		return ImmediateInvocation(node.Parent)
	}
	return ImmediateInvocation(node)
}

func hasDefinitelySuppliedArgument(parameter *ast.Node, parameters []*ast.Node, invocation *ast.Node) bool {
	invocationArguments := tsx.Arguments(invocation)
	index := 0
	for _, current := range parameters {
		if name := current.Name(); name.Kind == ast.KindIdentifier && name.Text() == "this" {
			continue
		}
		var argument *ast.Node
		if index < len(invocationArguments) {
			argument = sharedmisc.UnwrapExpression(invocationArguments[index])
		}
		index++
		if argument == nil || argument.Kind == ast.KindSpreadElement {
			return false
		}
		if current != parameter {
			continue
		}
		return ast.IsStringLiteralLike(argument) ||
			argument.Kind == ast.KindNumericLiteral ||
			argument.Kind == ast.KindBigIntLiteral ||
			argument.Kind == ast.KindArrayLiteralExpression ||
			argument.Kind == ast.KindObjectLiteralExpression ||
			argument.Kind == ast.KindTrueKeyword ||
			argument.Kind == ast.KindFalseKeyword ||
			argument.Kind == ast.KindNullKeyword
	}
	return false
}

func isExecutedChild(node *ast.Node, child *ast.Node, body *ast.Node) bool {
	if astSemanticsIsFunctionWithBody(node) {
		if functionInvocation(node) != nil {
			return child != tsx.Unreparse(node.Body()) || asteriskToken(node) == nil
		}
		return child.Kind == ast.KindComputedPropertyName || child.Kind == ast.KindDecorator || child.Kind == ast.KindParameter
	}
	if node.Kind == ast.KindParameter && node.Parent != body && astSemanticsIsFunctionWithBody(node.Parent) {
		invocation := functionInvocation(node.Parent)
		if invocation != nil && child == tsx.Unreparse(node.Initializer()) {
			return !hasDefinitelySuppliedArgument(node, tsx.Parameters(node.Parent), invocation)
		}
		if invocation == nil && child.Kind != ast.KindDecorator {
			return false
		}
	}
	if node.Kind == ast.KindPropertyDeclaration && child == tsx.Unreparse(node.Initializer()) {
		return ast.GetCombinedModifierFlags(node)&ast.ModifierFlagsStatic != 0 || ImmediateInvocation(node.Parent) != nil
	}
	return true
}

// isAwaited: whether what follows the invocation waits for it to finish, as in `await (async () => {})()`.
func isAwaited(invocation *ast.Node) bool {
	current := invocation
	for sharedmisc.UnwrapExpression(current.Parent) == invocation {
		current = current.Parent
	}
	return current.Parent.Kind == ast.KindAwaitExpression
}

// suspensionOperands is what an async function evaluates last before each place it can suspend: the operand of every
// `await` of its own, and the iterable of every `for await`.
func suspensionOperands(asyncBody *ast.Node) []*ast.Node {
	var operands []*ast.Node
	pending := []*ast.Node{asyncBody}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsFunctionLike(node) {
			continue
		}
		if node.Kind == ast.KindAwaitExpression {
			operands = append(operands, tsx.Unreparse(node.Expression()))
		} else if node.Kind == ast.KindForOfStatement && node.AsForInOrOfStatement().AwaitModifier != nil {
			operands = append(operands, tsx.Unreparse(node.Expression()))
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	return operands
}

// suspensionsInside is the suspension operands that bound what runs immediately inside `node`. An invoked async
// function adds one unless the code that follows waits for it; an await inside an already detached function does not
// make that code wait.
func suspensionsInside(node *ast.Node, outer []*ast.Node) []*ast.Node {
	if !astSemanticsIsFunctionWithBody(node) || node.Body() == nil {
		return outer
	}
	if !IsAsyncFunction(node) {
		return outer
	}
	invocation := functionInvocation(node)
	if invocation == nil || (len(outer) == 0 && isAwaited(invocation)) {
		return outer
	}
	return append(slices.Clone(outer), suspensionOperands(node.Body())...)
}

// isInElseOf: an `else` branch never follows what its `then` branch suspended on.
func isInElseOf(node *ast.Node, operand *ast.Node) bool {
	contains := func(container *ast.Node, inner *ast.Node) bool {
		return inner.Pos() >= container.Pos() && inner.End() <= container.End()
	}
	return tsx.FindAncestor(operand, func(candidate *ast.Node) bool {
		if candidate.Kind != ast.KindIfStatement {
			return false
		}
		ifStatement := candidate.AsIfStatement()
		return ifStatement.ElseStatement != nil && contains(ifStatement.ElseStatement, node) && contains(ifStatement.ThenStatement, operand)
	}) != nil
}

// runsAfter: whether the node takes effect only after the suspension: it ends no earlier than the operand without
// being part of it, as the assignment in `value = await load()` does.
func runsAfter(node *ast.Node, operand *ast.Node) bool {
	if node.End() < operand.End() || (node.Pos() >= operand.Pos() && node.End() <= operand.End()) {
		return false
	}
	return !isInElseOf(node, operand)
}

// ForEachExecutedNode visits `body` and its descendants in source order, skipping what runs only when called: the
// bodies and defaults of uncalled functions, generator bodies, and unconstructed instance field initializers. What an
// invoked async function runs after suspending is skipped too, unless the code that follows awaits it. An explicit
// stack keeps deep operator chains off the call stack.
func ForEachExecutedNode(body *ast.Node, visit func(node *ast.Node)) {
	type executedEntry struct {
		node        *ast.Node
		suspensions []*ast.Node
	}
	pending := []executedEntry{{node: body}}
	for len(pending) > 0 {
		entry := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		node := entry.node
		suspended := slices.ContainsFunc(entry.suspensions, func(operand *ast.Node) bool { return runsAfter(node, operand) })
		if !suspended {
			visit(node)
		}
		inside := entry.suspensions
		if node != body {
			inside = suspensionsInside(node, entry.suspensions)
		}
		var children []executedEntry
		tsx.ForEachChild(node, func(child *ast.Node) {
			if node == body || isExecutedChild(node, child, body) {
				children = append(children, executedEntry{node: child, suspensions: inside})
			}
		})
		for index := len(children) - 1; index >= 0; index-- {
			pending = append(pending, children[index])
		}
	}
}

func isZeroNumber(text string) bool {
	return numberOf(strings.ReplaceAll(text, "_", "")) == 0
}

// StaticFalsy: unshadowed `undefined` and `NaN`, `void x`, zero, `false`, `null` and empty strings.
func StaticFalsy(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value.Kind == ast.KindIdentifier {
		return IsUnshadowedGlobal(value, "undefined", typeChecker) || IsUnshadowedGlobal(value, "NaN", typeChecker)
	}
	if value.Kind == ast.KindVoidExpression {
		return true
	}
	if value.Kind == ast.KindPrefixUnaryExpression {
		prefix := value.AsPrefixUnaryExpression()
		operand := sharedmisc.UnwrapExpression(prefix.Operand)
		if prefix.Operator == ast.KindPlusToken || prefix.Operator == ast.KindMinusToken {
			return (operand.Kind == ast.KindNumericLiteral && isZeroNumber(operand.Text())) ||
				(prefix.Operator == ast.KindMinusToken && operand.Kind == ast.KindBigIntLiteral &&
					isZeroNumber(strings.TrimSuffix(operand.Text(), "n")))
		}
	}
	if value.Kind == ast.KindNumericLiteral {
		return isZeroNumber(value.Text())
	}
	if value.Kind == ast.KindBigIntLiteral {
		return isZeroNumber(strings.TrimSuffix(value.Text(), "n"))
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text() == ""
	}
	return value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindNullKeyword
}

// StaticNullish is `null`, `void x` and an unshadowed `undefined`.
func StaticNullish(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value.Kind == ast.KindIdentifier {
		return IsUnshadowedGlobal(value, "undefined", typeChecker)
	}
	return value.Kind == ast.KindVoidExpression || value.Kind == ast.KindNullKeyword
}

// StaticTruthy is values that are truthy as written: `true`, nonzero numbers, non-empty strings, and what creates an
// object.
func StaticTruthy(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value.Kind == ast.KindPrefixUnaryExpression {
		prefix := value.AsPrefixUnaryExpression()
		isSign := prefix.Operator == ast.KindPlusToken || prefix.Operator == ast.KindMinusToken
		operand := sharedmisc.UnwrapExpression(prefix.Operand)
		// Unary plus throws on bigint and therefore has no truth value.
		isNumber := operand.Kind == ast.KindNumericLiteral || (prefix.Operator == ast.KindMinusToken && operand.Kind == ast.KindBigIntLiteral)
		return isSign && isNumber && !StaticFalsy(value, typeChecker)
	}
	if value.Kind == ast.KindNumericLiteral || value.Kind == ast.KindBigIntLiteral || ast.IsStringLiteralLike(value) {
		return !StaticFalsy(value, typeChecker)
	}
	switch value.Kind {
	case ast.KindTrueKeyword, ast.KindObjectLiteralExpression, ast.KindArrayLiteralExpression, ast.KindArrowFunction,
		ast.KindFunctionExpression, ast.KindNewExpression:
		return true
	}
	return false
}

// NeverEvaluatesRight takes the BinaryExpression node whose left and operatorToken the TypeScript destructures:
// whether the left side alone shows that the right side of `&&`, `||` or `??` never runs.
func NeverEvaluatesRight(binary *ast.Node, typeChecker *checker.Checker) bool {
	expression := binary.AsBinaryExpression()
	left := expression.Left
	switch expression.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return StaticFalsy(left, typeChecker)
	case ast.KindBarBarToken:
		return StaticTruthy(left, typeChecker)
	case ast.KindQuestionQuestionToken:
		return StaticTruthy(left, typeChecker) || (StaticFalsy(left, typeChecker) && !StaticNullish(left, typeChecker))
	}
	return false
}

// IsPrimitiveGetter is isPrimitiveGetter of ast-semantics.ts.
func IsPrimitiveGetter(property *ast.Node) bool {
	if property.Kind != ast.KindGetAccessor {
		return false
	}
	body := property.Body()
	if body == nil || len(body.Statements()) != 1 {
		return false
	}
	statement := body.Statements()[0]
	if statement.Kind != ast.KindReturnStatement {
		return false
	}
	value := sharedmisc.UnwrapExpression(statement.Expression())
	return value == nil ||
		ast.IsStringLiteralLike(value) ||
		value.Kind == ast.KindNumericLiteral ||
		value.Kind == ast.KindBigIntLiteral ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

// EffectiveProperty is the own property a read of key uses, searching spreads of object literals in place. A setter
// preserves an earlier getter until a data property intervenes. The TypeScript result 'unknown' (a dynamic key or
// spread hides the answer) is the second result true with a nil property; undefined (nothing sets the key) is a nil
// property with false. A nil options is the omitted argument; spreadDepth starts at 0.
func EffectiveProperty(object *ast.Node, key string, options *EffectivePropertyOptions, spreadDepth int) (property *ast.Node, unknown bool) {
	var typeChecker *checker.Checker
	if options != nil {
		typeChecker = options.Checker
	}
	var setter *ast.Node
	properties := object.Properties()
	for position := len(properties) - 1; position >= 0; position-- {
		current := properties[position]
		if current.Kind == ast.KindSpreadAssignment {
			if spreadDepth >= maxSpreadDepth {
				return nil, true
			}
			expression := sharedmisc.UnwrapExpression(current.Expression())
			var spread *ast.Node
			if expression.Kind == ast.KindObjectLiteralExpression {
				spread = expression
			} else if options != nil && options.ResolveSpread != nil {
				spread = options.ResolveSpread(expression)
			}
			if spread == nil || spread.Kind != ast.KindObjectLiteralExpression {
				return nil, true
			}
			// Spreading reads getters, which can change a different property before its value is copied. Callers that
			// guard spread getters treat any getter this way, including one for the requested key.
			for _, entry := range spread.Properties() {
				if entry.Kind != ast.KindGetAccessor {
					continue
				}
				entryName, hasName := StaticPropertyName(entry.Name(), typeChecker)
				if (options != nil && options.GuardSpreadGetters) || ((!hasName || entryName != key) && !IsPrimitiveGetter(entry)) {
					return nil, true
				}
			}
			found, foundUnknown := EffectiveProperty(spread, key, options, spreadDepth+1)
			if foundUnknown {
				return nil, true
			}
			if found != nil {
				if setter != nil {
					return setter, false
				}
				return found, false
			}
			continue
		}
		propertyName := current.Name()
		name, hasName := StaticPropertyName(propertyName, typeChecker)
		if !hasName && propertyName != nil && propertyName.Kind == ast.KindComputedPropertyName {
			return nil, true
		}
		if !hasName || name != key {
			continue
		}
		// A plain colon assignment to __proto__ sets the prototype instead of creating an own property.
		if name == "__proto__" && current.Kind == ast.KindPropertyAssignment && propertyName.Kind != ast.KindComputedPropertyName {
			continue
		}
		if current.Kind == ast.KindSetAccessor {
			if setter == nil {
				setter = current
			}
			continue
		}
		if current.Kind == ast.KindGetAccessor {
			return current, false
		}
		if setter != nil {
			return setter, false
		}
		return current, false
	}
	return setter, false
}

// matchesAccessorKey: an unknown or dynamic accessor name may be the watched key, so it never proves the write
// unrelated.
func matchesAccessorKey(name *ast.Node, key *string) bool {
	staticName, hasName := StaticPropertyName(name, nil)
	return key == nil || !hasName || staticName == *key
}

// prototypeLiteral: an explicit `__proto__: { ... }` sets the literal's prototype, so the prototype's accessors and
// iterator answer later reads. A computed or shorthand `__proto__` stays an own property instead.
func prototypeLiteral(object *ast.Node) *ast.Node {
	for _, entry := range object.Properties() {
		if entry.Kind != ast.KindPropertyAssignment || entry.Name().Kind == ast.KindComputedPropertyName {
			continue
		}
		if name, ok := StaticPropertyName(entry.Name(), nil); ok && name == "__proto__" {
			value := sharedmisc.UnwrapExpression(entry.Initializer())
			if value != nil && value.Kind == ast.KindObjectLiteralExpression {
				return value
			}
			return nil
		}
	}
	return nil
}

func ownGetter(object *ast.Node, key *string) bool {
	return slices.ContainsFunc(object.Properties(), func(property *ast.Node) bool {
		return property.Kind == ast.KindGetAccessor && matchesAccessorKey(property.Name(), key)
	})
}

func ownSetter(object *ast.Node, key *string) bool {
	return slices.ContainsFunc(object.Properties(), func(property *ast.Node) bool {
		return property.Kind == ast.KindSetAccessor && matchesAccessorKey(property.Name(), key)
	})
}

// DeclaresGetter: a getter declared in the literal or its prototype runs when its key is read, and its body can
// rewrite the selected property through `this`. A nil key is the omitted argument.
func DeclaresGetter(object *ast.Node, key *string) bool {
	if object.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	prototype := prototypeLiteral(object)
	return (prototype != nil && DeclaresGetter(prototype, key)) || ownGetter(object, key)
}

// DeclaresSetter is the setter counterpart of DeclaresGetter: a setter runs the same way when its key is written.
func DeclaresSetter(object *ast.Node, key *string) bool {
	if object.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	prototype := prototypeLiteral(object)
	return (prototype != nil && DeclaresSetter(prototype, key)) || ownSetter(object, key)
}

// DeclaresIterator is whether `Array.from(object)` can call an iterator the object literal or its prototype declares,
// or copies from a spread, whose body can then rewrite the object through `this`. A computed key it cannot resolve
// might be `Symbol.iterator`.
func DeclaresIterator(object *ast.Node, typeChecker *checker.Checker) bool {
	if object.Kind != ast.KindObjectLiteralExpression {
		return false
	}
	prototype := prototypeLiteral(object)
	if prototype != nil && DeclaresIterator(prototype, typeChecker) {
		return true
	}
	return slices.ContainsFunc(object.Properties(), func(property *ast.Node) bool {
		if property.Kind == ast.KindSpreadAssignment {
			return true
		}
		name := property.Name()
		if name.Kind != ast.KindComputedPropertyName {
			return false
		}
		if _, hasName := StaticPropertyName(name, nil); hasName {
			return false
		}
		key := sharedmisc.UnwrapExpression(name.Expression())
		if key.Kind != ast.KindPropertyAccessExpression && key.Kind != ast.KindElementAccessExpression {
			return true
		}
		member, hasMember := StaticMemberName(key)
		// A known member of the global `Symbol` other than `iterator` cannot be the array iterator.
		return !hasMember || member == "iterator" || !IsUnshadowedGlobal(tsx.Unreparse(key.Expression()), "Symbol", typeChecker)
	})
}

// IsEffectivelySet is whether key ends up set to a value that is not statically falsy: `{ timeout: 0 }`,
// `{ timeout: undefined }` and `{ timeout: 1, ...{ timeout: void 0 } }` are not set. The second result is false where
// a spread or computed key hides the answer (TypeScript undefined).
func IsEffectivelySet(object *ast.Node, key string, typeChecker *checker.Checker) (set bool, known bool) {
	property, unknown := EffectiveProperty(object, key, nil, 0)
	if unknown {
		return false, false
	}
	if property == nil || property.Kind == ast.KindSetAccessor {
		return false, true
	}
	if property.Kind == ast.KindPropertyAssignment {
		return !StaticFalsy(property.Initializer(), typeChecker), true
	}
	if property.Kind == ast.KindShorthandPropertyAssignment {
		return !StaticFalsy(property.Name(), typeChecker), true
	}
	if property.Kind == ast.KindGetAccessor && property.Body() != nil {
		for _, statement := range property.Body().Statements() {
			if statement.Kind == ast.KindReturnStatement {
				expression := statement.Expression()
				return expression != nil && !StaticFalsy(expression, typeChecker), true
			}
			mayReturnEffective := false
			if statement.Kind != ast.KindFunctionDeclaration {
				ForEachExecutedNode(statement, func(node *ast.Node) {
					if node.Kind == ast.KindReturnStatement && tsx.FindAncestor(node, ast.IsFunctionLike) == property &&
						node.Expression() != nil && !StaticFalsy(node.Expression(), typeChecker) {
						mayReturnEffective = true
					}
				})
			}
			if mayReturnEffective {
				return true, true
			}
		}
		return false, true
	}
	return true, true
}

// ImportedMember is the module export a callee names, through aliased, default, namespace and require bindings:
// exported is a named export, 'default', or '*' for a whole required module. A member of a namespace, required module
// or default import (`pg.Pool`, `pg['Pool']`) is that module's export.
func ImportedMember(target *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	callee := sharedmisc.UnwrapExpression(target)
	if callee.Kind == ast.KindIdentifier {
		excludeNamespaces := false
		return ResolveImportedBinding(callee, typeChecker, &ImportBindingOptions{IncludeNamespaceImports: &excludeNamespaces, IncludeDefaultMembers: true})
	}
	if callee.Kind != ast.KindPropertyAccessExpression && callee.Kind != ast.KindElementAccessExpression {
		return nil
	}
	member, hasMember := StaticMemberName(callee)
	owner := ResolveImportedBinding(sharedmisc.UnwrapExpression(callee.Expression()), typeChecker, &ImportBindingOptions{IncludeDefaultMembers: true})
	if !hasMember || owner == nil || owner.Exported == nil || (*owner.Exported != "*" && *owner.Exported != "default") {
		return nil
	}
	return &model.ModuleBinding{Module: owner.Module, Exported: &member}
}
