// Port of lib/reliability/react-state-initial.ts.

package corejsonworking

import (
	"strconv"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Largest integer a JavaScript number holds exactly (Number.MAX_SAFE_INTEGER).
const maxSafeInteger = 9007199254740991

const (
	listLengthNone      = ""
	listLengthOwn       = "own"
	listLengthInherited = "inherited"
)

var listConstructorName = jsre.MustCompile(`^(?:(?:Big)?(?:Int|Uint|Float)\d+(?:Clamped)?)?Array$`, "")

// Kept per file so each state does not walk the whole file again. The maps are only read by name, never iterated.
var identifiersByFile = rule.NewKey[map[*ast.SourceFile]*identifiersByName]("R-rel-core-json-working.identifiersByFile")

// Whether a state binding skips an assignment to a property, so repeated writes do not check the same uses again.
var verdictsByBinding = rule.NewKey[map[*ast.Node]map[string]bool]("R-rel-core-json-working.verdictsByBinding")

func identifiersNamed(name *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	sourceFile := ast.GetSourceFileOfNode(name)
	cache := identifiersByFile.InChecker(typeChecker, func() map[*ast.SourceFile]*identifiersByName {
		return map[*ast.SourceFile]*identifiersByName{}
	})
	identifiers, found := cache[sourceFile]
	if !found {
		identifiers = &identifiersByName{}
		relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
			if ast.IsIdentifier(node) {
				identifiers.add(node)
			}
			return false
		}, nil)
		cache[sourceFile] = identifiers
	}
	return identifiers.named(name.Text())
}

func usesOf(name *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(name)
	uses := []*ast.Node{}
	for _, use := range identifiersNamed(name, typeChecker) {
		if use.Pos() != name.Pos() && sharedmisc.SymbolOf(use, typeChecker) == symbol {
			uses = append(uses, use)
		}
	}
	return uses
}

// The node that stands where `node` is used, past wrappers such as parentheses, `as` and `!`.
func outermostWrapper(node *ast.Node) *ast.Node {
	outer := node
	for {
		parent := tsx.Parent(outer)
		if sharedmisc.UnwrapExpression(parent) == parent {
			return outer
		}
		outer = parent
	}
}

func isNonNullishLiteral(value *ast.Node) bool {
	literal := sharedmisc.UnwrapExpression(value)
	if ast.IsPrefixUnaryExpression(literal) {
		return literal.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
			isNonNullishLiteral(literal.AsPrefixUnaryExpression().Operand)
	}
	return ast.IsStringLiteralLike(literal) ||
		ast.IsNumericLiteral(literal) ||
		ast.IsBigIntLiteral(literal) ||
		literal.Kind == ast.KindTrueKeyword ||
		literal.Kind == ast.KindFalseKeyword
}

// Whether the logical assignment `operator` leaves a property that holds `value` alone.
func skipsAssignment(operator ast.Kind, value *ast.Node, typeChecker *checker.Checker) bool {
	if operator == ast.KindQuestionQuestionEqualsToken {
		return isNonNullishLiteral(value)
	}
	if operator == ast.KindBarBarEqualsToken {
		return isNonNullishLiteral(value) && !coresyntaxast.StaticFalsy(value, typeChecker)
	}
	return operator == ast.KindAmpersandAmpersandEqualsToken && coresyntaxast.StaticFalsy(value, typeChecker)
}

// What an object literal's own `member` starts as, when nothing later in the literal may replace it.
func initialValue(initial *ast.Node, member string) *ast.Node {
	object := sharedmisc.UnwrapExpression(initial)
	if !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	property, _ := coresyntaxast.EffectiveProperty(object, member, nil, 0)
	if property == nil {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return property.Initializer()
	}
	return nil
}

// Where the numeric `length` of an array literal, or of a built-in `Array` or typed array, lives. An array owns one
// that cannot be removed. A typed array inherits it, so changing the prototype changes what is read.
func listLength(initial *ast.Node, typeChecker *checker.Checker) string {
	value := sharedmisc.UnwrapExpression(initial)
	if ast.IsArrayLiteralExpression(value) {
		return listLengthOwn
	}
	if !ast.IsNewExpression(value) || !ast.IsIdentifier(expressionOf(value)) {
		return listLengthNone
	}
	constructorName := expressionOf(value).Text()
	if !listConstructorName.Test(constructorName) {
		return listLengthNone
	}
	var declarations []*ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(expressionOf(value)); symbol != nil {
		declarations = symbol.Declarations
	}
	isBuiltIn := len(declarations) > 0
	for _, declaration := range declarations {
		if !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			isBuiltIn = false
			break
		}
	}
	if !isBuiltIn {
		return listLengthNone
	}
	if constructorName == "Array" {
		return listLengthOwn
	}
	return listLengthInherited
}

// What is called when `name` is the callee, allowing the parentheses that `stateSetterCalledBy` allows.
func parenthesized(name *ast.Node) *ast.Node {
	outer := name
	for ast.IsParenthesizedExpression(tsx.Parent(outer)) {
		outer = tsx.Parent(outer)
	}
	return outer
}

// `setState(state)`, which gives React the object it already holds.
func isSetBack(use *ast.Node, state *ast.Symbol, typeChecker *checker.Checker) bool {
	callee := parenthesized(use)
	call := tsx.Parent(callee)
	if !ast.IsCallExpression(call) || tsx.Unreparse(expressionOf(call)) != callee {
		return false
	}
	argument := argumentAt(call, 0)
	if argument == nil {
		return false
	}
	argument = sharedmisc.UnwrapExpression(argument)
	return ast.IsIdentifier(argument) && typeChecker.GetSymbolAtLocation(argument) == state
}

// A typed array reads these keys from its own elements, so no getter can run. Number.isSafeInteger(Number(key)) with
// String(index) === key means a canonical non-negative decimal.
func isElementKey(key string) bool {
	index, err := strconv.ParseUint(key, 10, 64)
	return err == nil && index <= maxSafeInteger && strconv.FormatUint(index, 10) == key
}

type memberProof struct {
	member             string
	skips              func(operator ast.Kind) bool
	hasElements        bool
	isPrimitiveSibling func(key string) bool
}

// The only uses of the state that cannot change `member`, or let other code do so: `setState(state)`, a logical
// assignment to `state.member` that its initial value skips, and a safe read of an own property or typed array element.
func keepsMember(use *ast.Node, proof memberProof, setter *ast.Symbol, typeChecker *checker.Checker) bool {
	value := outermostWrapper(use)
	parent := tsx.Parent(value)
	if ast.IsCallExpression(parent) && argumentAt(parent, 0) != nil && tsx.Unreparse(argumentAt(parent, 0)) == value {
		callee := coresyntaxast.WithoutParentheses(expressionOf(parent))
		return ast.IsIdentifier(callee) && typeChecker.GetSymbolAtLocation(callee) == setter
	}
	if !coreresource.IsAccess(parent) || tsx.Unreparse(expressionOf(parent)) != value {
		return false
	}
	key, found := coresyntaxast.StaticMemberName(parent)
	if !found || (key != proof.member && !(proof.hasElements && isElementKey(key)) && !proof.isPrimitiveSibling(key)) {
		return false
	}
	target := outermostWrapper(parent)
	write := tsx.Parent(target)
	if key == proof.member &&
		ast.IsBinaryExpression(write) &&
		tsx.Unreparse(write.AsBinaryExpression().Left) == target &&
		proof.skips(write.AsBinaryExpression().OperatorToken.Kind) {
		return true
	}
	return !ast.IsAssignmentTarget(target) && !ast.IsDeleteExpression(write)
}

func provesSkip(binding *ast.Node, member string, operator ast.Kind, typeChecker *checker.Checker) bool {
	if !ast.IsBindingElement(binding) || !ast.IsIdentifier(binding.Name()) {
		return false
	}
	pattern := binding.Parent
	if !ast.IsArrayBindingPattern(pattern) {
		return false
	}
	elements := pattern.Elements()
	if len(elements) == 0 || elements[0].Pos() != binding.Pos() {
		return false
	}
	if len(elements) < 2 {
		return false
	}
	setterElement := elements[1]
	if !ast.IsBindingElement(setterElement) || !ast.IsIdentifier(setterElement.Name()) {
		return false
	}
	declaration := pattern.Parent
	// A module-level binding could be exported, so only one inside a function has all its uses in view.
	if !ast.IsVariableDeclaration(declaration) || tsx.FindAncestor(declaration, ast.IsFunctionLike) == nil {
		return false
	}
	if !coresyntaxast.HasBitMask(declaration.Parent.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) {
		return false
	}
	if declaration.Initializer() == nil {
		return false
	}
	initializer := coresyntaxast.WithoutParentheses(tsx.Unreparse(declaration.Initializer()))
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	if name, found := collections.ImportedName(expressionOf(initializer), typeChecker, collections.REACT_MODULES); !found || name != "useState" {
		return false
	}
	initial := argumentAt(initializer, 0)
	if initial == nil {
		return false
	}
	isNullishAssignment := func(kind ast.Kind) bool { return kind == ast.KindQuestionQuestionEqualsToken }
	list := listLengthNone
	if isNullishAssignment(operator) && member == "length" {
		list = listLength(initial, typeChecker)
	}
	var value *ast.Node
	if list == listLengthNone {
		value = initialValue(initial, member)
	}
	var skips func(operator ast.Kind) bool
	if list != listLengthNone {
		skips = isNullishAssignment
	} else if value != nil {
		skips = func(kind ast.Kind) bool { return skipsAssignment(kind, value, typeChecker) }
	}
	if skips == nil || !skips(operator) {
		return false
	}
	state := typeChecker.GetSymbolAtLocation(binding.Name())
	setter := typeChecker.GetSymbolAtLocation(setterElement.Name())
	if state == nil || setter == nil {
		return false
	}
	// Any other setter call, or the setter handed elsewhere, could replace the state with a value that is not known.
	for _, use := range usesOf(setterElement.Name(), typeChecker) {
		if !isSetBack(use, state, typeChecker) {
			return false
		}
	}
	// No use of an array can make its own `length` nullish, so only replacing the state matters.
	if list == listLengthOwn {
		return true
	}
	proof := memberProof{
		member:      member,
		skips:       skips,
		hasElements: list == listLengthInherited,
		isPrimitiveSibling: func(key string) bool {
			sibling := initialValue(initial, key)
			return sibling != nil && (isNonNullishLiteral(sibling) || coresyntaxast.StaticFalsy(sibling, typeChecker))
		},
	}
	for _, use := range usesOf(binding.Name(), typeChecker) {
		if !keepsMember(use, proof, setter, typeChecker) {
			return false
		}
	}
	return true
}

// Whether `state.member` certainly holds a value that the logical assignment `operator` does not replace.
func isSkippedByInitialValue(operator ast.Kind, target *ast.Node, typeChecker *checker.Checker) bool {
	root := sharedmisc.UnwrapExpression(expressionOf(target))
	member, found := coresyntaxast.StaticMemberName(target)
	if !found || !ast.IsIdentifier(root) {
		return false
	}
	binding := firstDeclaration(typeChecker.GetSymbolAtLocation(root))
	if binding == nil {
		return false
	}
	cache := verdictsByBinding.InChecker(typeChecker, func() map[*ast.Node]map[string]bool {
		return map[*ast.Node]map[string]bool{}
	})
	verdicts, hasVerdicts := cache[binding]
	if !hasVerdicts {
		verdicts = map[string]bool{}
		cache[binding] = verdicts
	}
	key := strconv.Itoa(int(operator)) + " " + member
	verdict, cached := verdicts[key]
	if !cached {
		verdict = provesSkip(binding, member, operator, typeChecker)
		verdicts[key] = verdict
	}
	return verdict
}
