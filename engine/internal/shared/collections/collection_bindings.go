package collections

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const SmallLiteralLimit = 8

// A literal list of plain values is as cheap to scan as a Set is to build up to roughly this
// length.
const ConstantListLimit = 16

// A list of distinct enum or literal values cannot outgrow its declared members; larger unions are
// not hand-sized.
const FiniteDomainLimit = 64

// Constant tables are authored by hand, so they stay short even past the inline limit.
const ConstantTableLimit = 20

const MaxBoundDepth = 8

// Arrays, SetTypes and RepeatableCollections are never mutated after initialisation.
var Arrays = jskit.NewSet("Array", "ReadonlyArray")
var SetTypes = jskit.NewSet("Set", "ReadonlySet")
var RepeatableCollections = jskit.NewSet("Array", "ReadonlyArray", "Set", "ReadonlySet", "Map", "ReadonlyMap")

// FallbackOperatorSet is the TS object literal `{ has(kind) }`.
type FallbackOperatorSet struct{}

// Has reports whether the token kind is `??` or `||`.
func (FallbackOperatorSet) Has(kind ast.Kind) bool {
	return kind == ast.KindQuestionQuestionToken || kind == ast.KindBarBarToken
}

var FallbackOperators = FallbackOperatorSet{}

// Never mutated after initialisation.
var mutatingMethods = jskit.NewSet(
	"add",
	"clear",
	"copyWithin",
	"delete",
	"fill",
	"pop",
	"push",
	"reverse",
	"set",
	"shift",
	"sort",
	"splice",
	"unshift",
)
var callbacksReceivingArray = jskit.NewSet(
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
)

// writesByChecker is `writesByChecker`: the checker keys the state, the iteration site keys the inner map. The inner map
// belongs to the goroutine that analyses the checker's program.
var writesByChecker = rule.NewKey[map[*ast.Node]*model.WrittenBindings]("collections.written-bindings")

func IsAccessExpression(node *ast.Node) bool {
	return node.Kind == ast.KindPropertyAccessExpression || node.Kind == ast.KindElementAccessExpression
}

// ListsProperties: every compiler type can list its properties.
func ListsProperties(typ *checker.Type) bool {
	return typ != nil
}

func hasInitializer(declaration *ast.Node) bool {
	return declaration.Initializer() != nil
}

func HasIdentifierName(parameter *ast.Node) bool {
	return parameter.Name().Kind == ast.KindIdentifier
}

// The type annotation of a variable, parameter or property, which is where a tuple type is written.
func DeclaredTypeNode(declaration *ast.Node) *ast.Node {
	if declaration != nil &&
		(declaration.Kind == ast.KindVariableDeclaration ||
			declaration.Kind == ast.KindParameter ||
			declaration.Kind == ast.KindPropertyDeclaration ||
			declaration.Kind == ast.KindPropertySignature) {
		return tsx.DeclaredType(declaration)
	}
	return nil
}

// The value a variable, parameter or property starts with.
func DeclaredInitializer(declaration *ast.Node) *ast.Node {
	if declaration != nil &&
		(declaration.Kind == ast.KindVariableDeclaration ||
			declaration.Kind == ast.KindParameter ||
			declaration.Kind == ast.KindPropertyDeclaration) {
		return tsx.Unreparse(declaration.Initializer())
	}
	return nil
}

func SameIdentifier(expression *ast.Node, target *ast.Node) bool {
	return expression.Kind == ast.KindIdentifier && expression.Text() == target.Text()
}

func TypeParts(typ *checker.Type) []*checker.Type {
	if typ.IsUnion() {
		if types := typ.Types(); types != nil {
			return types
		}
	}
	return []*checker.Type{typ}
}

// SyncCallback returns nil when the expression is not a synchronous arrow or function expression.
func SyncCallback(expression *ast.Node) model.CallbackFunction {
	if expression == nil {
		return nil
	}
	callback := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if callback.Kind != ast.KindArrowFunction && callback.Kind != ast.KindFunctionExpression {
		return nil
	}
	if ast.GetCombinedModifierFlags(callback)&ast.ModifierFlagsAsync == 0 && callback.BodyData().AsteriskToken == nil {
		return callback
	}
	return nil
}

func ResolvedSymbol(identifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return typeChecker.GetAliasedSymbol(symbol)
	}
	return symbol
}

func isModuleLevel(declaration *ast.Node) bool {
	parent := declaration.Parent
	if parent == nil || parent.Parent == nil || parent.Parent.Parent == nil {
		return false
	}
	return parent.Parent.Parent.Kind == ast.KindSourceFile
}

func IsConstAssertion(initializer *ast.Node) bool {
	expression := tsx.Unreparse(initializer)
	for expression.Kind == ast.KindParenthesizedExpression {
		expression = tsx.Unreparse(expression.Expression())
	}
	if expression.Kind != ast.KindAsExpression {
		return false
	}
	asserted := expression.AsAsExpression().Type
	return asserted.Kind == ast.KindTypeReference &&
		asserted.AsTypeReferenceNode().TypeName.Kind == ast.KindIdentifier &&
		asserted.AsTypeReferenceNode().TypeName.Text() == "const"
}

func IsObjectAssign(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := tsx.Unreparse(call.Expression())
	if callee.Kind != ast.KindPropertyAccessExpression ||
		callee.Name().Text() != "assign" ||
		tsx.Unreparse(callee.Expression()).Kind != ast.KindIdentifier ||
		tsx.Unreparse(callee.Expression()).Text() != "Object" ||
		ast.IsOptionalChain(call) {
		return false
	}
	name, ok := StandardInterface(call, typeChecker)
	return ok && name == "ObjectConstructor"
}

func NativeCollection(expression *ast.Node, names *jskit.Set[string], typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetTypeAtLocation(expression).Symbol()
	if symbol == nil || !names.Has(symbol.Name) {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

// Cache by iteration site so multiple lookups in one loop share a single write scan.
func WrittenBindings(owner *ast.Node, typeChecker *checker.Checker) *model.WrittenBindings {
	// Watch builds can reuse a loop's syntax tree with a new checker's symbols.
	writesByOwner := writesByChecker.InChecker(typeChecker, func() map[*ast.Node]*model.WrittenBindings {
		return map[*ast.Node]*model.WrittenBindings{}
	})
	if known, ok := writesByOwner[owner]; ok {
		return known
	}
	bindings := &model.WrittenBindings{
		Mutated:    jskit.NewSet[*ast.Symbol](),
		Passed:     jskit.NewMap[*ast.Symbol, int](),
		Reassigned: jskit.NewMap[*ast.Symbol, *ast.Node](),
		Aliases:    jskit.NewSet[string](),
	}
	var alias func(expression *ast.Node)
	alias = func(expression *ast.Node) {
		if expression == nil {
			return
		}
		value := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if value.Kind == ast.KindIdentifier {
			// A same-named binding in a nested scope can only make this proof more conservative.
			bindings.Aliases.Add(value.Text())
		} else if value.Kind == ast.KindConditionalExpression {
			conditional := value.AsConditionalExpression()
			alias(conditional.WhenTrue)
			alias(conditional.WhenFalse)
		}
	}
	record := func(expression *ast.Node) {
		target := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if target.Kind == ast.KindIdentifier {
			bindings.Mutated.Add(typeChecker.GetSymbolAtLocation(target))
		}
	}
	recordPassed := func(expression *ast.Node, position int) {
		target := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if target.Kind != ast.KindIdentifier {
			return
		}
		symbol := typeChecker.GetSymbolAtLocation(target)
		earliest := position
		if known, ok := bindings.Passed.Get(symbol); ok {
			earliest = min(position, known)
		}
		bindings.Passed.Set(symbol, earliest)
	}
	var recordAssignment func(target *ast.Node)
	recordAssignment = func(target *ast.Node) {
		if target.Kind == ast.KindArrayLiteralExpression {
			for _, element := range target.AsArrayLiteralExpression().Elements.Nodes {
				if element.Kind == ast.KindSpreadElement {
					element = element.Expression()
				}
				recordAssignment(ast.SkipOuterExpressions(element, ast.OEKAll))
			}
			return
		}
		if target.Kind == ast.KindObjectLiteralExpression {
			for _, property := range target.AsObjectLiteralExpression().Properties.Nodes {
				if property.Kind == ast.KindShorthandPropertyAssignment {
					recordAssignment(property.Name())
				} else if property.Kind == ast.KindPropertyAssignment {
					recordAssignment(ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll))
				} else if property.Kind == ast.KindSpreadAssignment {
					recordAssignment(ast.SkipOuterExpressions(property.Expression(), ast.OEKAll))
				}
			}
			return
		}
		if target.Kind == ast.KindIdentifier {
			var symbol *ast.Symbol
			if target.Parent.Kind == ast.KindShorthandPropertyAssignment {
				symbol = typeChecker.GetShorthandAssignmentValueSymbol(target.Parent)
			} else {
				symbol = typeChecker.GetSymbolAtLocation(target)
			}
			if bindings.Reassigned.Has(symbol) {
				bindings.Reassigned.Set(symbol, nil)
			} else {
				bindings.Reassigned.Set(symbol, target)
			}
			return
		}
		accessed := target
		for IsAccessExpression(accessed) {
			accessed = ast.SkipOuterExpressions(accessed.Expression(), ast.OEKAll)
		}
		record(accessed)
	}
	// loadwise-reviewed high-branch-complexity -- flat dispatch over independent, mutually exclusive syntax kinds that feed one shared bindings record; each arm is one line
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindBinaryExpression && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			binary := node.AsBinaryExpression()
			recordAssignment(ast.SkipOuterExpressions(binary.Left, ast.OEKAll))
			alias(binary.Right)
		} else if node.Kind == ast.KindVariableDeclaration || node.Kind == ast.KindPropertyAssignment {
			alias(node.Initializer())
		} else if node.Kind == ast.KindShorthandPropertyAssignment {
			alias(node.Name())
		} else if node.Kind == ast.KindExportSpecifier {
			if propertyName := node.AsExportSpecifier().PropertyName; propertyName != nil {
				alias(propertyName)
			} else {
				alias(node.Name())
			}
		} else if node.Kind == ast.KindArrayLiteralExpression {
			for _, element := range node.AsArrayLiteralExpression().Elements.Nodes {
				alias(element)
			}
		} else if node.Kind == ast.KindReturnStatement {
			alias(node.Expression())
		} else if node.Kind == ast.KindArrowFunction && node.Body().Kind != ast.KindBlock {
			alias(node.Body())
		} else if node.Kind == ast.KindNewExpression {
			for _, argument := range tsx.Arguments(node) {
				alias(argument)
			}
		} else if (node.Kind == ast.KindForOfStatement || node.Kind == ast.KindForInStatement) &&
			node.AsForInOrOfStatement().Initializer.Kind != ast.KindVariableDeclarationList {
			recordAssignment(ast.SkipOuterExpressions(node.AsForInOrOfStatement().Initializer, ast.OEKAll))
		} else if node.Kind == ast.KindDeleteExpression {
			recordAssignment(ast.SkipOuterExpressions(node.Expression(), ast.OEKAll))
		} else if node.Kind == ast.KindPrefixUnaryExpression &&
			(node.AsPrefixUnaryExpression().Operator == ast.KindPlusPlusToken || node.AsPrefixUnaryExpression().Operator == ast.KindMinusMinusToken) {
			recordAssignment(ast.SkipOuterExpressions(node.AsPrefixUnaryExpression().Operand, ast.OEKAll))
		} else if node.Kind == ast.KindPostfixUnaryExpression &&
			(node.AsPostfixUnaryExpression().Operator == ast.KindPlusPlusToken || node.AsPostfixUnaryExpression().Operator == ast.KindMinusMinusToken) {
			recordAssignment(ast.SkipOuterExpressions(node.AsPostfixUnaryExpression().Operand, ast.OEKAll))
		} else if node.Kind == ast.KindCallExpression {
			access := tsx.Unreparse(node.Expression())
			arguments := tsx.Arguments(node)
			if access.Kind == ast.KindPropertyAccessExpression && mutatingMethods.Has(access.Name().Text()) {
				record(access.Expression())
			} else if access.Kind == ast.KindPropertyAccessExpression &&
				callbacksReceivingArray.Has(access.Name().Text()) &&
				len(arguments) > 0 {
				// Built-in iteration callbacks can expose the source as their last argument.
				callback := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
				if !ast.IsFunctionLike(callback) || len(tsx.Parameters(callback)) >= 3 || hasRestParameter(callback) {
					alias(access.Expression())
				}
			} else if access.Kind == ast.KindElementAccessExpression {
				key := ast.SkipOuterExpressions(access.AsElementAccessExpression().ArgumentExpression, ast.OEKAll)
				if !ast.IsStringLiteralLike(key) || mutatingMethods.Has(key.Text()) {
					record(access.Expression())
				}
			}
			// A callee taking the array can change membership through its argument, from the call onward.
			// The built-in Object.assign only reads its sources, so just its target counts.
			passedArguments := arguments
			if IsObjectAssign(node, typeChecker) && len(passedArguments) > 1 {
				passedArguments = passedArguments[:1]
			}
			for _, argument := range passedArguments {
				recordPassed(argument, node.Pos())
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(owner)
	writesByOwner[owner] = bindings
	return bindings
}

// hasRestParameter is `callback.parameters.some((parameter) => parameter.dotDotDotToken)`.
func hasRestParameter(callback *ast.Node) bool {
	for _, parameter := range tsx.Parameters(callback) {
		if parameter.AsParameterDeclaration().DotDotDotToken != nil {
			return true
		}
	}
	return false
}

func ExternalBinding(identifier *ast.Node, owner *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	binding := symbol.ValueDeclaration
	if binding.Kind != ast.KindParameter && binding.Kind != ast.KindVariableDeclaration {
		return nil
	}
	if ast.GetSourceFileOfNode(binding) == ast.GetSourceFileOfNode(owner) && binding.Pos() >= owner.Pos() && binding.End() <= owner.End() {
		return nil
	}
	return symbol
}

func MayChange(symbol *ast.Symbol, owner *ast.Node, typeChecker *checker.Checker) bool {
	writes := WrittenBindings(owner, typeChecker)
	return writes.Mutated.Has(symbol) || writes.Passed.Has(symbol) || writes.Reassigned.Has(symbol)
}

// A call after the use cannot change what the use already read, so only earlier calls count there.
func MayChangeBefore(symbol *ast.Symbol, scope *ast.Node, usePosition int, typeChecker *checker.Checker) bool {
	writes := WrittenBindings(scope, typeChecker)
	if writes.Mutated.Has(symbol) || writes.Reassigned.Has(symbol) {
		return true
	}
	passedAt, passed := writes.Passed.Get(symbol)
	if !passed {
		passedAt = math.MaxInt
	}
	return passedAt < usePosition
}

// A const declaration whose value nobody in this file or its declaring file changes before the use. Returns nil when
// there is none.
func UnchangedConstant(identifier *ast.Node, typeChecker *checker.Checker) *model.UnchangedConstant {
	return UnchangedConstantBefore(identifier, identifier, typeChecker)
}

// UnchangedConstantBefore lets a known reader use the call's position, so
// passing the constant to that call does not itself count as a prior escape.
func UnchangedConstantBefore(identifier, use *ast.Node, typeChecker *checker.Checker) *model.UnchangedConstant {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	declarationSymbol := ResolvedSymbol(identifier, typeChecker)
	if declarationSymbol == nil || declarationSymbol.ValueDeclaration == nil {
		return nil
	}
	binding := declarationSymbol.ValueDeclaration
	if binding.Kind != ast.KindVariableDeclaration || !hasInitializer(binding) || binding.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	imported := symbol != declarationSymbol
	exported := ast.GetCombinedModifierFlags(binding)&ast.ModifierFlagsExport != 0
	if exported && !imported && !IsConstAssertion(binding.Initializer()) {
		return nil
	}
	scope := tsx.FindAncestor(binding, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || node.Kind == ast.KindSourceFile
	})
	if scope == nil {
		return nil
	}
	usePosition := math.MaxInt
	if ast.GetSourceFileOfNode(scope) == ast.GetSourceFileOfNode(identifier) {
		usePosition = use.Pos()
	}
	if MayChangeBefore(declarationSymbol, scope, usePosition, typeChecker) {
		return nil
	}
	if imported && MayChangeBefore(symbol, ast.GetSourceFileOfNode(identifier).AsNode(), use.Pos(), typeChecker) {
		return nil
	}
	return &model.UnchangedConstant{Binding: binding, Scope: scope, Imported: imported}
}
