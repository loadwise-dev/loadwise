// Port of lib/security/request-forgery/ssrf-options-hazards.ts.
//
// Whether an options object a client call reads can be rewritten or escape before the call, so a filtering
// agent or fixed address proven at one point may no longer hold.
package requestforgeryrootcookie

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// transportOptionNames are the options the filtering-agent proof reads, including got's `agent: { http, https }`
// object. A write to another field, such as `headers` or `timeout`, cannot replace the agent.
var transportOptionNames = map[string]bool{
	"agent": true, "httpAgent": true, "httpsAgent": true, "dispatcher": true, "http": true, "https": true,
}

func writesTransportOption(access *ast.Node) bool {
	if ast.IsPropertyAccessExpression(access) {
		return transportOptionNames[access.Name().Text()]
	}
	key := sharedmisc.UnwrapExpression(access.AsElementAccessExpression().ArgumentExpression)
	// A computed key can name any field.
	return key == nil || !ast.IsStringLiteralLike(key) || transportOptionNames[key.Text()]
}

func isMutatedPropertyAccess(access *ast.Node) bool {
	parent := tsx.Parent(access)
	if ast.IsDeleteExpression(parent) {
		return true
	}
	if ast.IsPrefixUnaryExpression(parent) {
		operator := parent.AsPrefixUnaryExpression().Operator
		if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
			return true
		}
	}
	if ast.IsPostfixUnaryExpression(parent) {
		operator := parent.AsPostfixUnaryExpression().Operator
		if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
			return true
		}
	}
	return ast.IsBinaryExpression(parent) &&
		tsx.Unreparse(parent.AsBinaryExpression().Left) == access &&
		isAssignmentToken(parent.AsBinaryExpression().OperatorToken.Kind)
}

// readOnlyCallees are calls that read an options object without keeping or changing it.
var readOnlyCallees = map[string]bool{
	"JSON.stringify":  true,
	"Object.keys":     true,
	"Object.values":   true,
	"Object.entries":  true,
	"structuredClone": true,
}
var mutatingCallees = map[string]bool{
	"Object.assign": true, "Object.defineProperty": true, "Object.defineProperties": true,
}

// optionsHazard is OptionsHazard of the TypeScript: a reference to an options object that can change it or let
// another name reach it.
type optionsHazard struct {
	node             *ast.Node
	inNestedFunction bool
}

var hazardsByDeclaration = rule.NewKey[map[*ast.Node][]optionsHazard]("requestforgeryrootcookie.hazardsByDeclaration")

func isWrapperNode(node *ast.Node) bool {
	return ast.IsParenthesizedExpression(node) ||
		ast.IsAsExpression(node) ||
		ast.IsNonNullExpression(node) ||
		ast.IsSatisfiesExpression(node) ||
		ast.IsTypeAssertion(node)
}

func isHazardousReference(reference *ast.Node, context *model.SecurityRuleContext) bool {
	child := reference
	for child.Parent != nil && isWrapperNode(child.Parent) {
		child = child.Parent
	}
	parent := child.Parent
	if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && parent.Expression() == child {
		return isMutatedPropertyAccess(parent) && writesTransportOption(parent)
	}
	if ast.IsCallExpression(parent) || ast.IsNewExpression(parent) {
		arguments := parent.Arguments()
		if indexOfNode(arguments, child) < 0 {
			return false
		}
		if ast.IsNewExpression(parent) {
			return true
		}
		calleeText := nodeText(parent.Expression())
		if mutatingCallees[calleeText] {
			return arguments[0] == child
		}
		if readOnlyCallees[calleeText] || strings.HasPrefix(calleeText, "console.") {
			return false
		}
		return clientCall(parent, context) == nil
	}
	if ast.IsVariableDeclaration(parent) {
		return parent.Initializer() == child && ast.IsIdentifier(parent.Name())
	}
	if ast.IsBinaryExpression(parent) {
		return isAssignmentToken(parent.AsBinaryExpression().OperatorToken.Kind)
	}
	return ast.IsShorthandPropertyAssignment(parent) ||
		ast.IsPropertyAssignment(parent) ||
		ast.IsReturnStatement(parent) ||
		ast.IsArrayLiteralExpression(parent) ||
		ast.IsArrowFunction(parent) ||
		ast.IsExportAssignment(parent) ||
		ast.IsYieldExpression(parent)
}

// optionsHazards is every hazardous reference to the options object, found once per declaration.
func optionsHazards(declaration *ast.Node, symbol *ast.Symbol, context *model.SecurityRuleContext) []optionsHazard {
	cache := hazardsByDeclaration.InProgram(context.Program, func() map[*ast.Node][]optionsHazard {
		return map[*ast.Node][]optionsHazard{}
	})
	if cached, known := cache[declaration]; known {
		return cached
	}
	declarationScope := secmisc.ScopeOf(declaration)
	hazards := []optionsHazard{}
	referencesOptions := func(identifier *ast.Node) bool {
		parent := tsx.Parent(identifier)
		// `typeof options` names the variable in a type; it reads no runtime value.
		if ast.IsTypeQueryNode(parent) {
			return false
		}
		var referenced *ast.Symbol
		if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == identifier {
			referenced = context.Checker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			referenced = context.Checker.GetSymbolAtLocation(identifier)
		}
		return referenced == symbol
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) &&
			node != declaration.Name() &&
			referencesOptions(node) &&
			isHazardousReference(node, context) {
			hazards = append(hazards, optionsHazard{node: node, inNestedFunction: secmisc.ScopeOf(node) != declarationScope})
		}
		tsx.ForEachChild(node, visit)
	}
	visit(declarationScope)
	cache[declaration] = hazards
	return hazards
}

// enclosingLoops are the loops around `use` inside its function: a later statement in a loop runs before the next
// pass.
func enclosingLoops(use *ast.Node) []*ast.Node {
	loops := []*ast.Node{}
	for node := tsx.Parent(use); node != nil && !ast.IsFunctionLike(node); node = tsx.Parent(node) {
		if ast.IsIterationStatement(node, false) {
			loops = append(loops, node)
		}
	}
	return loops
}

// optionsMutatedOrEscaped is true when the options object may change, or be reached through another name, before
// `use` reads it.
func optionsMutatedOrEscaped(use *ast.Node, declaration *ast.Node, context *model.SecurityRuleContext) bool {
	symbol := context.Checker.GetSymbolAtLocation(declaration.Name())
	if symbol == nil {
		return true
	}
	if ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return true
	}
	hazards := optionsHazards(declaration, symbol, context)
	if len(hazards) == 0 {
		return false
	}
	if secmisc.ScopeOf(declaration) != secmisc.ScopeOf(use) {
		return true
	}
	useStart := nodeStart(use)
	// A loop body that also declares the options builds a fresh object each pass; a `for` initializer runs once, so that loop carries it.
	loops := []*ast.Node{}
	for _, loop := range enclosingLoops(use) {
		if nodeStart(declaration) < nodeStart(loop) ||
			declaration.End() > loop.End() ||
			(ast.IsForStatement(loop) && loop.AsForStatement().Initializer == declaration.Parent) {
			loops = append(loops, loop)
		}
	}
	for _, hazard := range hazards {
		if hazard.inNestedFunction || nodeStart(hazard.node) < useStart {
			return true
		}
		for _, loop := range loops {
			if nodeStart(hazard.node) >= nodeStart(loop) && hazard.node.End() <= loop.End() {
				return true
			}
		}
	}
	return false
}
