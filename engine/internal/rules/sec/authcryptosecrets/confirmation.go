// Evidence that shows findings of the TLS, VM and Server Action rules by default.
package authcryptosecrets

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// The names an environment module is imported under.
	envModuleName = jsre.MustCompile(`^(?:env|environment)$`, "i")
	limiterCall   = jsre.MustCompile(`limit|throttle|quota|captcha|turnstile`, "i")
	// Custom session checks read the request before they trust it.
	requestReadCalls = map[string]bool{"cookies": true, "headers": true}
	// A test that reads the deployment or asks another function may refuse everyone outside development.
	refusalTest      = jsre.MustCompile(`\benv\b|\(`, "")
	evaluatingScript = jsre.MustCompile(`eval|\bFunction\s*\(`, "i")
	// A setting by which an operator asks for an unverified connection.
	unverifiedSetting = jsre.MustCompile(`insecure|self_?signed|unauthorized|verif|ignore|skip|trust|ssl_?mode`, "i")
	// Code that checks the peer certificate itself after connecting.
	manualVerification = jsre.MustCompile(`getPeerCertificate|fingerprint256|\.authorized\b|\.authorizationError\b`, "")
	addressOption      = jsre.MustCompile(`^(?:host|hostname|servername|url|uri|baseURL|connectionString|node|endpoint)$`, "i")
	// A loopback address, or a name with no dot, which only a local or container network resolves.
	privateAddress = jsre.MustCompile(`^(?:[a-z][a-z\d+.-]*:\/\/)?(?:[^@\/]*@)?(?:127\.\d+\.\d+\.\d+|\[?::1\]?|[\w-]+|[\w.-]+\.(?:localhost|internal|local))(?::\d+)?(?:[\/?].*)?$`, "i")
	modelCalls     = map[string]bool{"generateText": true, "streamText": true, "generateObject": true, "streamObject": true, "embed": true, "embedMany": true}
)

// confirmed marks a finding as proven, which shows a rule that is hidden by default.
func confirmed(reason string) *rule.Object {
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", reason)
}

// isFixedByDeployment reports a `rejectUnauthorized: false` that no caller or user setting decides. A
// connection the code checks itself, one to a private address, and a server asking for client certificates
// are not such.
func isFixedByDeployment(property *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return false
	}
	options := tsx.Parent(property)
	if !ast.IsObjectLiteralExpression(options) || secexposure.HasSpread(options) ||
		secexposure.FindProperty(options, "checkServerIdentity") != nil || secexposure.FindProperty(options, "requestCert") != nil ||
		manualVerification.Test(context.File.Text()) || isPrivateConnection(options, context) {
		return false
	}
	for child, parent := property, tsx.Parent(property); parent != nil; child, parent = parent, tsx.Parent(parent) {
		switch {
		case ast.IsIfStatement(parent):
			if !isDeploymentChoice(parent.Expression(), context) {
				return false
			}
		case ast.IsConditionalExpression(parent):
			condition := parent.AsConditionalExpression().Condition
			if child != condition && !isDeploymentChoice(condition, context) {
				return false
			}
		case ast.IsBinaryExpression(parent):
			binary := parent.AsBinaryExpression()
			if isShortCircuit(binary.OperatorToken.Kind) && child == binary.Right && !isDeploymentChoice(binary.Left, context) {
				return false
			}
		// Options spread into another object can be replaced there.
		case ast.IsSpreadAssignment(parent), ast.IsCaseClause(parent), ast.IsDefaultClause(parent), ast.IsCatchClause(parent):
			return false
		case ast.IsBlock(parent):
			if !earlierExitsReadOnlyEnvironment(parent, child, context) {
				return false
			}
		}
	}
	return true
}

// isDeploymentChoice reports a condition on the environment that is not itself a request to skip the check.
func isDeploymentChoice(condition *ast.Node, context *model.SecurityRuleContext) bool {
	return !unverifiedSetting.Test(textOf(condition)) && readsOnlyEnvironment(condition, context, 0)
}

// isPrivateConnection reports options that belong to a fixed address on this machine or a container
// network, directly or through the const they are kept in.
func isPrivateConnection(options *ast.Node, context *model.SecurityRuleContext) bool {
	for child, parent := options, tsx.Parent(options); parent != nil; child, parent = parent, tsx.Parent(parent) {
		switch {
		case ast.IsObjectLiteralExpression(child) && hasPrivateAddress(child), isPrivateRequest(parent):
			return true
		case ast.IsVariableDeclaration(parent):
			return ast.IsIdentifier(parent.Name()) &&
				slices.ContainsFunc(coresyntaxast.ReferencesOf(parent.Name(), context.File.AsNode(), context.Checker), func(reference *ast.Node) bool {
					return tsx.FindAncestor(reference, isPrivateRequest) != nil
				})
		case ast.IsStatement(parent), ast.IsFunctionLike(parent):
			return false
		}
	}
	return false
}

func isPrivateText(value *ast.Node) bool {
	value = unwrapExpr(value)
	if value != nil && ast.IsTemplateExpression(value) {
		return privateAddress.Test(value.AsTemplateExpression().Head.Text())
	}
	text, ok := getStringLiteral(value)
	return ok && privateAddress.Test(text)
}

func hasPrivateAddress(object *ast.Node) bool {
	return slices.ContainsFunc(object.Properties(), func(property *ast.Node) bool {
		name, _ := secexposure.PropertyKeyName(property.Name())
		return name == "socketPath" || addressOption.Test(name) && ast.IsPropertyAssignment(property) && isPrivateText(property.Initializer())
	})
}

// isPrivateRequest reports `get('https://localhost:8443', options)`. A bare word there need not be a host.
func isPrivateRequest(node *ast.Node) bool {
	if !ast.IsCallExpression(node) && !ast.IsNewExpression(node) {
		return false
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return false
	}
	return strings.Contains(textOf(arguments[0]), "://") && isPrivateText(arguments[0])
}

func isShortCircuit(kind ast.Kind) bool {
	return kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken || kind == ast.KindQuestionQuestionToken
}

// A guard clause that returns before `statement` chooses the connection as much as an enclosing `if`.
func earlierExitsReadOnlyEnvironment(block, statement *ast.Node, context *model.SecurityRuleContext) bool {
	for _, earlier := range tsx.Statements(block) {
		if earlier == statement {
			break
		}
		if ast.IsIfStatement(earlier) && returnsFrom(earlier) && !isDeploymentChoice(earlier.Expression(), context) {
			return false
		}
	}
	return true
}

func returnsFrom(node *ast.Node) bool {
	return ast.IsReturnStatement(node) ||
		!ast.IsFunctionLike(node) && tsx.ForEachChildUntil(node, returnsFrom)
}

// How many consts a condition is followed through.
const maxConditionDepth = 3

// readsOnlyEnvironment reports a condition built from `process.env`, an imported `env` module and
// consts of those.
func readsOnlyEnvironment(node *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	switch {
	case ast.IsPropertyAccessExpression(node):
		return readsOnlyEnvironment(node.Expression(), context, depth)
	case ast.IsIdentifier(node):
		return isEnvironmentName(node, context, depth)
	}
	return !tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return !readsOnlyEnvironment(child, context, depth) })
}

func isEnvironmentName(identifier *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	name := identifier.Text()
	if name == "undefined" || coresyntaxast.IsUnshadowedGlobal(identifier, "process", context.Checker) {
		return true
	}
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if ast.IsImportClause(declaration) || ast.IsImportSpecifier(declaration) || ast.IsNamespaceImport(declaration) {
		return envModuleName.Test(name)
	}
	return depth < maxConditionDepth && ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil &&
		tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 &&
		readsOnlyEnvironment(declaration.Initializer(), context, depth+1)
}

// evaluatesContext reports a fixed script that evaluates text from its context, as `safeEval(input)` does.
// Any other fixed script only handles the untrusted value as data.
func evaluatesContext(code, initializer *ast.Node) bool {
	for _, script := range []*ast.Node{code, initializer} {
		if text, ok := getStringLiteral(script); ok && evaluatingScript.Test(text) {
			return true
		}
	}
	return false
}

// serverActionProof names what an anonymous visitor gets from an action that has no session check. An
// action inside a wrapper or a component may be guarded there.
func serverActionProof(function *ast.Node, context *model.SecurityRuleContext) *rule.Object {
	body := function.Body()
	if body == nil || !secexposure.FileMentions(context.File, []string{"ai"}) ||
		ast.IsCallExpression(tsx.Parent(function)) || coresyntaxast.EnclosingFunction(tsx.Parent(function)) != nil {
		return nil
	}
	call := firstModelCall(body, context)
	if call == nil || mayRefuseCaller(body, call) {
		return nil
	}
	return confirmed(evidence.AnonymousModelSpend)
}

// firstModelCall is the first call in body that runs a model through the AI SDK.
func firstModelCall(body *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	var found *ast.Node
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			info := context.LibraryCall(node)
			if info != nil && info.Module != nil && *info.Module == "ai" && info.Exported != nil && modelCalls[*info.Exported] {
				found = node
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	visit(body)
	return found
}

// mayRefuseCaller reports code that can identify, limit or refuse the caller, or bill another key. Any
// step before the model call that is awaited, or called for its effect alone, may be such a check.
func mayRefuseCaller(body, modelCall *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		before := node.End() <= modelCall.Pos()
		switch {
		case ast.IsCallExpression(node):
			name, object := getCalleeName(node), getCalleeObjectName(node)
			if requestReadCalls[name] || limiterCall.Test(name) || limiterCall.Test(object) ||
				before && object != "console" && (ast.IsAwaitExpression(tsx.Parent(node)) || ast.IsExpressionStatement(tsx.Parent(node))) {
				return true
			}
		case ast.IsIfStatement(node):
			if before && returnsFrom(node) && refusalTest.Test(textOf(node.Expression())) {
				return true
			}
		case ast.IsPropertyAssignment(node), ast.IsShorthandPropertyAssignment(node):
			if name, _ := secexposure.PropertyKeyName(node.Name()); name == "apiKey" {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(body)
}
