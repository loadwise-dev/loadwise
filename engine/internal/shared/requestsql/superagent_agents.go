// Port of lib/performance/request/superagent-agents.ts.
package requestsql

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// superagent agents (`superagent.agent()`), which keep cookies and defaults across the requests made
// on them, and the literal counts superagent's `.retry(n)` and `.redirects(n)` take.

const superagentModule = "superagent"

var superagentRequestMethods = map[string]bool{"get": true, "post": true, "put": true, "patch": true, "del": true, "delete": true, "head": true, "options": true}
var namespaceExports = map[string]bool{"default": true, "*": true}

// AgentDefaults is the TS `AgentDefaults` interface.
type AgentDefaults struct {
	Methods  []string
	Exported bool
}

// isAgentCreation: `superagent.agent()`, or `agent()` imported from superagent.
func isAgentCreation(expression *ast.Node, typeChecker *checker.Checker) bool {
	call := sharedmisc.UnwrapExpression(expression)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsIdentifier(callee) {
		binding := coresyntaxast.ResolveImportedBinding(callee, typeChecker, nil)
		return binding != nil && binding.Module == superagentModule && binding.Exported != nil && *binding.Exported == "agent"
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "agent" {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(sharedmisc.UnwrapExpression(callee.Expression()), typeChecker, nil)
	if binding == nil || binding.Module != superagentModule {
		return false
	}
	exported := ""
	if binding.Exported != nil {
		exported = *binding.Exported
	}
	return namespaceExports[exported]
}

// chainedDefaults: the defaults chained onto an agent where it is created, `superagent.agent().redirects(0)`, or
// ok=false when the expression is not an agent.
func chainedDefaults(expression *ast.Node, typeChecker *checker.Checker) (defaults []string, ok bool) {
	defaults = []string{}
	current := sharedmisc.UnwrapExpression(expression)
	for !isAgentCreation(current, typeChecker) {
		if !ast.IsCallExpression(current) {
			return nil, false
		}
		callee := sharedmisc.UnwrapExpression(current.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return nil, false
		}
		defaults = append(defaults, callee.Name().Text())
		current = sharedmisc.UnwrapExpression(callee.Expression())
	}
	return defaults, true
}

func calledMember(use *ast.Node) (string, bool) {
	access := tsx.Parent(use)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != use {
		return "", false
	}
	call := tsx.Parent(access)
	if ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == access {
		return access.Name().Text(), true
	}
	return "", false
}

// SuperagentAgentDefaults returns the defaults set on the agent a request is made on, for
// `superagent.agent().get(url)` or `agent.get(url)` with `const agent = superagent.agent()`. Nil when the call is no
// agent request, or when the agent is used in a way that could set defaults the rule cannot see.
func SuperagentAgentDefaults(call *ast.Node, typeChecker *checker.Checker) *AgentDefaults {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return nil
	}
	memberName, _ := coresyntaxast.StaticMemberName(callee)
	if !superagentRequestMethods[memberName] {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	if !ast.IsIdentifier(receiver) {
		methods, ok := chainedDefaults(receiver, typeChecker)
		if !ok {
			return nil
		}
		return &AgentDefaults{Methods: methods, Exported: false}
	}
	initializer := sharedmisc.ConstInitializer(receiver, typeChecker)
	var defaults []string
	defaultsKnown := false
	if initializer != nil {
		defaults, defaultsKnown = chainedDefaults(initializer, typeChecker)
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(receiver); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if !defaultsKnown || declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	for _, use := range coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(declaration).AsNode(), typeChecker) {
		member, ok := calledMember(use)
		if !ok {
			return nil
		}
		if !superagentRequestMethods[member] {
			defaults = append(defaults, member)
		}
	}
	exported := ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0
	return &AgentDefaults{Methods: defaults, Exported: exported}
}

// LiteralCount: the value of a numeric literal count, read directly or through a `const`. Returns nil when undefined;
// expression may be nil. The exported signature is *int while the TS value is a JS number, so a fractional or huge
// count is rounded up to keep what both callers test (`> 0`, `!== 0`): 0.5 stays positive and Infinity stays non-zero.
// TODO(F-scan-program): return *float64 if a dependent needs the exact value.
func LiteralCount(expression *ast.Node, typeChecker *checker.Checker) *int {
	var value *ast.Node
	if expression != nil {
		value = sharedmisc.UnwrapExpression(expression)
	}
	if value != nil && ast.IsIdentifier(value) {
		value = sharedmisc.ConstInitializer(value, typeChecker)
	}
	if value != nil {
		value = sharedmisc.UnwrapExpression(value)
	}
	if value == nil || !ast.IsNumericLiteral(value) {
		return nil
	}
	number, ok := jskit.ToNumber(strings.ReplaceAll(value.Text(), "_", ""))
	if !ok || math.IsNaN(number) {
		return nil
	}
	count := math.MaxInt32
	if number < math.MaxInt32 {
		count = int(math.Ceil(number))
	}
	return &count
}
