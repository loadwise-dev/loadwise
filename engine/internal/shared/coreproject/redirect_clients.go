// Port of lib/security/redirect-clients.ts.
//
// ssrf-redirect-bypass for ky and superagent. ky passes fetch's `redirect` option through, so its calls are
// checked as fetch calls. superagent follows up to 5 redirects and has no options object; only a chained
// `.redirects(0)`, or one on the agent the request is made on, turns them off.
package coreproject

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/rel/queryloopsrequest"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// RedirectClient is the `{ client, method }` object the two functions return.
type RedirectClient struct {
	Client string
	Method string
}

// superagent sends the request when one of these consumes the chain.
var superagentConsumers = map[string]bool{"then": true, "catch": true, "end": true, "pipe": true}

func fetchLike() *RedirectClient {
	return &RedirectClient{Client: "fetch", Method: "fetch"}
}

func superagent() *RedirectClient {
	return &RedirectClient{Client: "superagent", Method: "request"}
}

// `await request`, or `request.then(...)` and the other calls that send it.
func sends(use *ast.Node) bool {
	value := queryloopsrequest.Outermost(use)
	if ast.IsAwaitExpression(tsx.Parent(value)) {
		return true
	}
	access := tsx.Parent(value)
	if !ast.IsPropertyAccessExpression(access) || !superagentConsumers[access.Name().Text()] {
		return false
	}
	consumer := tsx.Parent(access)
	return ast.IsCallExpression(consumer) && tsx.Unreparse(consumer.Expression()) == access
}

// The async function a value is returned from, which resolves it and so sends the request.
func returnedFromAsync(outer *ast.Node) bool {
	parent := tsx.Parent(outer)
	var owner *ast.Node
	if ast.IsReturnStatement(parent) {
		owner = tsx.FindAncestor(parent, ast.IsFunctionLike)
	} else if ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == outer {
		owner = parent
	}
	if owner == nil {
		return false
	}
	return slices.ContainsFunc(owner.ModifierNodes(), func(modifier *ast.Node) bool {
		return modifier.Kind == ast.KindAsyncKeyword
	})
}

// A `const` request whose every use sends it, so no later `.redirects(0)` can be added.
func sentLater(outer *ast.Node, typeChecker *checker.Checker) bool {
	holder := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(holder) || tsx.Unreparse(holder.Initializer()) != outer || !ast.IsIdentifier(holder.Name()) {
		return false
	}
	if !coresyntaxast.HasBitFlag(holder.Parent.Flags, ast.NodeFlagsConst) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(holder.Name(), ast.GetSourceFileOfNode(holder).AsNode(), typeChecker)
	return len(uses) > 0 && !slices.ContainsFunc(uses, func(use *ast.Node) bool { return !sends(use) })
}

// Reported only when the request is sent where it is built, held, or returned from an async function,
// a later `.redirects(0)` being possible otherwise, and follows redirects: a budget other than a literal
// 0, or no `.redirects()` on a method other than HEAD, which superagent starts at 0.
func superagentFollowsRedirects(call *ast.Node, typeChecker *checker.Checker) bool {
	chain := queryloopsrequest.ChainedCalls(call)
	calls, outer := chain.Calls, chain.Outer
	sent := slices.ContainsFunc(calls, func(chained *ast.Node) bool {
		return superagentConsumers[queryloopsrequest.ChainedName(chained)]
	}) ||
		ast.IsAwaitExpression(tsx.Parent(outer)) ||
		returnedFromAsync(outer) ||
		sentLater(outer, typeChecker)
	if !sent {
		return false
	}
	// A later `.redirects()` overrides an earlier one.
	var budget *ast.Node
	for index := len(calls) - 1; index >= 0; index-- {
		if queryloopsrequest.ChainedName(calls[index]) == "redirects" {
			budget = calls[index]
			break
		}
	}
	if budget == nil {
		name, known := coresyntaxast.StaticMemberName(sharedmisc.UnwrapExpression(call.Expression()))
		return !known || name != "head"
	}
	budgetArguments := tsx.Arguments(budget)
	if len(budgetArguments) == 0 {
		return false
	}
	count := requestsql.LiteralCount(budgetArguments[0], typeChecker)
	return count == nil || *count != 0
}

// OtherRedirectClient is otherRedirectClient; nil stands for undefined.
func OtherRedirectClient(call *ast.Node, context *model.SecurityRuleContext) *RedirectClient {
	if requestsql.IsKyCall(call, context.Checker) {
		return fetchLike()
	}
	target := queryloopsrequest.DescribeTimeoutCall(call, func(identifier *ast.Node) *model.ModuleBinding {
		return coresyntaxast.ResolveImportedBinding(identifier, context.Checker, nil)
	})
	if target == nil || target.Library != model.HttpLibrarySuperagent {
		return AgentRedirectClient(call, context.Checker)
	}
	if superagentFollowsRedirects(call, context.Checker) {
		return superagent()
	}
	return nil
}

// AgentRedirectClient is agentRedirectClient: a request made on a superagent agent whose own defaults leave
// redirects on. The TS context is Pick<SecurityRuleContext, 'checker'>, so only the checker is passed. Nil stands
// for undefined.
func AgentRedirectClient(call *ast.Node, typeChecker *checker.Checker) *RedirectClient {
	defaults := requestsql.SuperagentAgentDefaults(call, typeChecker)
	// Plugins or other modules can set defaults that are invisible at this request.
	if defaults == nil || defaults.Exported || slices.Contains(defaults.Methods, "use") || slices.Contains(defaults.Methods, "redirects") {
		return nil
	}
	if superagentFollowsRedirects(call, typeChecker) {
		return superagent()
	}
	return nil
}
