// Math.random() output that ends up as a token, code or secret.
package authcryptoplaintext

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var secretSubstrings = jsre.MustCompile(`token|secret|password|passwd|nonce|session|apiKey|resetCode|verif|invite|coupon|csrf`, "i")

// Short words that appear inside unrelated names (`mapping`, `footprint`, `asalt`), so they must be
// whole words.
var secretWords = map[string]bool{"pin": true, "otp": true, "salt": true}
var harmlessName = jsre.MustCompile(`jitter|delay|backoff|retry|sample|shuffle|color|index|offset|percent`, "i")
var identifierName = jsre.MustCompile(`^id$|[a-z0-9]Id$`, "")
var valueCarryingMathFunctions = map[string]bool{"floor": true, "round": true, "ceil": true, "trunc": true, "abs": true}
var valueCarryingConversions = map[string]bool{"String": true, "Number": true, "parseInt": true, "parseFloat": true, "BigInt": true}
var valueCarryingStringMethods = map[string]bool{
	"toString":    true,
	"substring":   true,
	"substr":      true,
	"slice":       true,
	"toFixed":     true,
	"toUpperCase": true,
	"toLowerCase": true,
	"padStart":    true,
	"padEnd":      true,
	"replace":     true,
	"concat":      true,
}

func isCarryingOperator(kind ast.Kind) bool {
	switch kind {
	case ast.KindPlusToken,
		ast.KindMinusToken,
		ast.KindAsteriskToken,
		ast.KindSlashToken,
		ast.KindPercentToken,
		ast.KindAsteriskAsteriskToken,
		ast.KindBarBarToken,
		ast.KindQuestionQuestionToken:
		return true
	}
	return false
}

var mathGlobal = []string{"Math"}

const followDepthLimit = 2
const aliasDepthLimit = 4
const mathRandomMessage = "`Math.random()` is predictable and must not produce tokens, codes or secrets. Use `crypto.randomBytes`, `crypto.randomInt` or `crypto.randomUUID`."

var messageOrCorrelationId = jsre.MustCompile(`(?:MessageId|CorrelationId)$`, "i")

func isConstDeclaration(declaration *ast.Node) bool {
	return declaration.Parent.Flags&ast.NodeFlagsConst != 0
}

// firstDeclaration is `symbol?.valueDeclaration ?? symbol?.declarations?.[0]`.
func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// `Math.random`, `Math['random']`, `const { random } = Math` and `const pick = Math.random`, with
// the global `Math`. depth is 0 for the first call.
func isMathRandom(callee *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(callee)
	if ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		member, named := coresyntaxast.StaticMemberName(value)
		return named && member == "random" &&
			coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(value.Expression()), "Math", typeChecker)
	}
	if !ast.IsIdentifier(value) || depth >= aliasDepthLimit {
		return false
	}
	declaration := firstDeclaration(typeChecker.GetSymbolAtLocation(value))
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		return isConstDeclaration(declaration) &&
			declaration.Initializer() != nil &&
			isMathRandom(declaration.Initializer(), typeChecker, depth+1)
	}
	if declaration == nil ||
		!ast.IsBindingElement(declaration) ||
		declaration.AsBindingElement().DotDotDotToken != nil ||
		!ast.IsObjectBindingPattern(declaration.Parent) {
		return false
	}
	variable := declaration.Parent.Parent
	if !ast.IsVariableDeclaration(variable) || !isConstDeclaration(variable) || variable.Initializer() == nil {
		return false
	}
	member := ""
	hasMember := false
	if propertyName := declaration.PropertyName(); propertyName != nil {
		member, hasMember = coresyntaxast.StaticPropertyName(propertyName, nil)
	} else if ast.IsIdentifier(declaration.Name()) {
		member, hasMember = declaration.Name().Text(), true
	}
	return hasMember && member == "random" &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(variable.Initializer()), "Math", typeChecker)
}

type nameClass string

const (
	nameClassNone       nameClass = ""
	nameClassSecret     nameClass = "secret"
	nameClassIdentifier nameClass = "identifier"
)

// classifyName: an empty name stands for the TypeScript's undefined, which classifies like ”.
func classifyName(name string) nameClass {
	if name == "" || harmlessName.Test(name) {
		return nameClassNone
	}
	if secretSubstrings.Test(name) {
		return nameClassSecret
	}
	for _, word := range secexposure.NameWords(name) {
		if secretWords[word] {
			return nameClassSecret
		}
	}
	if identifierName.Test(name) {
		return nameClassIdentifier
	}
	return nameClassNone
}

// slotIs is `slot === node` where `slot` is an expression slot of a parent: typescript-go holds a synthesized cast there
// for a JSDoc `@type`.
func slotIs(slot *ast.Node, node *ast.Node) bool {
	return tsx.Unreparse(slot) == node
}

func hasArgument(call *ast.Node, argument *ast.Node) bool {
	for _, candidate := range tsx.Arguments(call) {
		if slotIs(candidate, argument) {
			return true
		}
	}
	return false
}

func valueCarryingParent(current *ast.Node) *ast.Node {
	parent := tsx.Parent(current)
	if (ast.IsOuterExpression(parent, ast.OEKAll) && slotIs(parent.Expression(), current)) ||
		(ast.IsConditionalExpression(parent) && !slotIs(parent.AsConditionalExpression().Condition, current)) ||
		ast.IsTemplateSpan(parent) ||
		ast.IsTemplateExpression(parent) {
		return parent
	}
	if ast.IsBinaryExpression(parent) && isCarryingOperator(parent.AsBinaryExpression().OperatorToken.Kind) {
		return parent
	}
	if ast.IsElementAccessExpression(parent) && slotIs(parent.AsElementAccessExpression().ArgumentExpression, current) {
		return parent
	}
	if ast.IsPropertyAccessExpression(parent) && slotIs(parent.Expression(), current) {
		call := tsx.Parent(parent)
		if call != nil && ast.IsCallExpression(call) && slotIs(call.Expression(), parent) && valueCarryingStringMethods[parent.Name().Text()] {
			return call
		}
	}
	if ast.IsCallExpression(parent) && hasArgument(parent, current) {
		callee := ast.SkipOuterExpressions(parent.Expression(), ast.OEKAll)
		arguments := tsx.Arguments(parent)
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "charAt" && slotIs(arguments[0], current) {
			return parent
		}
		var carries bool
		if ast.IsPropertyAccessExpression(callee) {
			carries = ast.IsIdentifier(callee.Expression()) &&
				callee.Expression().Text() == "Math" &&
				valueCarryingMathFunctions[callee.Name().Text()]
		} else {
			carries = ast.IsIdentifier(callee) && valueCarryingConversions[callee.Text()]
		}
		if carries {
			return parent
		}
	}
	return nil
}

// landing is one place a generated value ends up in: its name, and whether the value only chose an existing element
// (`codes[index]`) instead of being built.
type landing struct {
	name   string
	picked bool
}

func landingNames(start *ast.Node, context *model.SecurityRuleContext) []string {
	names := []string{}
	for _, place := range landings(start, context, 0, false) {
		names = append(names, place.name)
	}
	return names
}

// landings chases only a bounded number of local aliases; terminal assignments and returns need no reference
// search. An empty name stands for the TypeScript's undefined. depth is 0 for the first call.
func landings(start *ast.Node, context *model.SecurityRuleContext, depth int, picked bool) []landing {
	current := start
	for tsx.Parent(current) != nil {
		next := valueCarryingParent(current)
		if next == nil {
			break
		}
		if ast.IsElementAccessExpression(next) {
			picked = true
		}
		current = next
	}
	parent := tsx.Parent(current)
	if parent == nil {
		return []landing{}
	}
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		if (binary.OperatorToken.Kind == ast.KindEqualsToken || binary.OperatorToken.Kind == ast.KindPlusEqualsToken) &&
			slotIs(binary.Right, current) {
			segment, _ := secexposure.LastSegment(binary.Left)
			return []landing{{segment, picked && binary.OperatorToken.Kind == ast.KindEqualsToken}}
		}
	}
	if ast.IsPropertyAssignment(parent) || ast.IsPropertyDeclaration(parent) {
		key, _ := secexposure.PropertyKeyName(parent.Name())
		return []landing{{key, picked}}
	}
	if ast.IsParameterDeclaration(parent) && slotIs(parent.Initializer(), current) {
		if ast.IsIdentifier(parent.Name()) {
			return []landing{{parent.Name().Text(), picked}}
		}
		return []landing{}
	}
	if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		places := []landing{{parent.Name().Text(), picked}}
		if depth < followDepthLimit {
			scope := coresyntaxast.EnclosingFunction(parent)
			if scope == nil {
				scope = context.File.AsNode()
			}
			for _, reference := range coresyntaxast.ReferencesOf(parent.Name(), scope, context.Checker) {
				places = append(places, landings(reference, context, depth+1, picked)...)
			}
		}
		return places
	}
	if ast.IsReturnStatement(parent) {
		function := coresyntaxast.EnclosingFunction(parent)
		if function == nil {
			return []landing{}
		}
		name, _ := secexposure.FunctionName(function)
		return []landing{{name, picked}}
	}
	if ast.IsArrowFunction(parent) && slotIs(parent.Body(), current) {
		name, _ := secexposure.FunctionName(parent)
		return []landing{{name, picked}}
	}
	return []landing{}
}

func includesSecret(names []string) bool {
	for _, name := range names {
		if classifyName(name) == nameClassSecret {
			return true
		}
	}
	return false
}

func includesIdentifier(names []string) bool {
	for _, name := range names {
		if classifyName(name) == nameClassIdentifier {
			return true
		}
	}
	return false
}

// `Math.random() < 0.5 ? 'alpha' : 'beta'`: the test picks one of two literals, so the result is
// one of two values anyone can read in the source. Nil is the TypeScript's undefined.
func literalChoice(call *ast.Node) *ast.Node {
	current := call
	for {
		parent := tsx.Parent(current)
		if parent == nil {
			break
		}
		isNegation := ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
		if !ast.IsOuterExpression(parent, ast.OEKAll) && !ast.IsBinaryExpression(parent) && !isNegation {
			break
		}
		current = parent
	}
	choice := tsx.Parent(current)
	if choice == nil || !ast.IsConditionalExpression(choice) || !slotIs(choice.AsConditionalExpression().Condition, current) {
		return nil
	}
	isLiteral := func(branch *ast.Node) bool {
		value := ast.SkipOuterExpressions(branch, ast.OEKAll)
		return ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value)
	}
	conditional := choice.AsConditionalExpression()
	if isLiteral(conditional.WhenTrue) && isLiteral(conditional.WhenFalse) {
		return choice
	}
	return nil
}

func checkLiteralChoice(call *ast.Node, context *model.SecurityRuleContext) {
	choice := literalChoice(call)
	if choice != nil && includesSecret(landingNames(choice, context)) {
		context.Report(
			call,
			"insecure-random-for-secret",
			mathRandomMessage,
			"The value only picks between fixed literals; confirm neither one is used as a secret.",
			nil,
		)
	}
}

func CheckMathRandom(call *ast.Node, context *model.SecurityRuleContext) {
	// An alias of the generator is followed only inside this file, so most files need no symbol lookup per call.
	if !secexposure.FileMentions(context.File, mathGlobal) || !isMathRandom(call.Expression(), context.Checker, 0) {
		return
	}
	names := landingNames(call, context)
	if len(names) == 0 {
		checkLiteralChoice(call, context)
		return
	}
	if names[0] != "" && messageOrCorrelationId.Test(names[0]) {
		context.Report(
			call,
			"insecure-random-for-secret",
			mathRandomMessage,
			"The value is only used as a message or correlation identifier; confirm it is not a secret or capability.",
			nil,
		)
		return
	}
	if includesSecret(names) {
		context.Report(call, "insecure-random-for-secret", mathRandomMessage, "", unguessableDetails(call, context))
		return
	}
	if includesIdentifier(names) {
		context.Report(
			call,
			"insecure-random-for-secret",
			mathRandomMessage,
			"The value is only used as an identifier; confirm it is not a secret or capability.",
			nil,
		)
	}
}
