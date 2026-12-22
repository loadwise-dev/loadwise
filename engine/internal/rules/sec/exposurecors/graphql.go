// Port of lib/security/exposure/graphql.ts.
package exposurecors

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// GraphqlNamespace is the `import * as` namespace of graphql.ts (see CorsNamespace for the name).
var GraphqlNamespace model.SecurityCheckModule

// Introspection or a playground that is switched on with a literal true.
const (
	graphqlRuleId       = "graphql-introspection-enabled"
	graphqlMessage      = "GraphQL introspection or the playground is enabled unconditionally, exposing the full schema in production. Enable it only outside production."
	nonProductionReason = "Only enabled outside production."
	serverClassName     = "ApolloServer"
)

func isGraphQlModuleCall(call *ast.Node) bool {
	callee := unwrap(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	receiver := tsx.Unreparse(callee.Expression())
	method := callee.Name().Text()
	return ast.IsIdentifier(receiver) && receiver.Text() == "GraphQLModule" && (method == "forRoot" || method == "forRootAsync")
}

func calleeText(call *ast.Node) string {
	callee := unwrap(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}

func isMercuriusRegistration(call *ast.Node, context *model.SecurityRuleContext) bool {
	plugin := unwrap(astkit.Argument(call, 0))
	if method, _ := secexposure.MethodName(call); method != "register" || plugin == nil || !ast.IsIdentifier(plugin) {
		return false
	}
	if plugin.Text() == "mercurius" {
		return true
	}
	binding := securitybindings.ImportedFrom(plugin, context.Checker)
	return binding != nil && binding.Module == "mercurius"
}

// True when literal is the options object of a GraphQL server: a direct argument, or what a
// useFactory returns.
func isServerOptions(literal *ast.Node, context *model.SecurityRuleContext) bool {
	parent := tsx.Parent(literal)
	if ast.IsNewExpression(parent) {
		return astkit.Argument(parent, 0) == literal && nodeText(tsx.Unreparse(parent.Expression())) == serverClassName
	}
	if ast.IsCallExpression(parent) {
		if !slices.ContainsFunc(tsx.Arguments(parent), func(value *ast.Node) bool { return tsx.Unreparse(value) == literal }) {
			return false
		}
		factoryName := calleeText(parent)
		return isGraphQlModuleCall(parent) || factoryName == "createYoga" || factoryName == "graphqlHTTP" ||
			isMercuriusRegistration(parent, context)
	}
	factory := tsx.FindAncestor(literal, ast.IsFunctionLike)
	if factory == nil {
		return false
	}
	registration := tsx.Parent(factory)
	if registration == nil || !ast.IsPropertyAssignment(registration) {
		return false
	}
	name, _ := secexposure.NameText(registration.Name())
	options := tsx.Parent(registration)
	return name == "useFactory" && isReturnedFrom(literal, factory) && ast.IsObjectLiteralExpression(options) &&
		ast.IsCallExpression(tsx.Parent(options)) && isGraphQlModuleCall(tsx.Parent(options))
}

func isReturnedFrom(literal, factory *ast.Node) bool {
	for parent := tsx.Parent(literal); parent != factory; parent = tsx.Parent(parent) {
		if !ast.IsParenthesizedExpression(parent) && !ast.IsReturnStatement(parent) && !ast.IsBlock(parent) {
			return false
		}
	}
	return true
}

// checkProperty of graphql.ts.
func graphqlCheckProperty(property *ast.Node, context *model.SecurityRuleContext) {
	if !ast.IsIdentifier(property.Name()) {
		return
	}
	switch property.Name().Text() {
	case "introspection", "playground", "graphiql":
	default:
		return
	}
	parent := tsx.Parent(property)
	if !secexposure.IsTrue(unwrap(property.Initializer())) || !ast.IsObjectLiteralExpression(parent) || !isServerOptions(parent, context) {
		return
	}
	reason := ""
	if context.FileContext.UnderNonProductionGuard(property) {
		reason = nonProductionReason
	}
	context.Report(property, graphqlRuleId, graphqlMessage, reason, nil)
}

// A depth or cost limit named anywhere in the options: validationRules, a Yoga plugin,
// graphql-armor or mercurius.
var limitOptionPattern = jsre.MustCompile(`depth|complexity|cost|armor`, "i")
var limitLibraryPattern = jsre.MustCompile(`graphql-depth-limit|graphql-armor|graphql-query-complexity`, "")

const (
	depthLimitRuleId     = "graphql-query-depth-unbounded"
	depthLimitMessage    = "This GraphQL server sets no query depth or cost limit, so one deeply nested query can exhaust it. Cap query depth and cost (for example with graphql-depth-limit, graphql-armor or a complexity rule)."
	unseenOptionsReason  = "The server options are not a visible object literal; confirm a depth or cost limit is set."
	projectLimitReason   = "The project imports a depth or cost limit library; confirm it is applied to this server."
	factoryOptionsReason = "The options come from a factory; confirm it sets a depth or cost limit."
)

func isQuotedPropertyName(node *ast.Node) bool {
	if !ast.IsStringLiteral(node) {
		return false
	}
	parent := tsx.Parent(node)
	return ast.IsPropertyAssignment(parent) && parent.Name() == node ||
		ast.IsElementAccessExpression(parent) && tsx.Unreparse(parent.AsElementAccessExpression().ArgumentExpression) == node
}

// Whether an identifier or property name in the options names a limit. String and template
// content, such as an inline schema, and comments are not names.
func namesLimit(node *ast.Node) bool {
	// A field or resolver named cost or depth is application data, not a configured limit.
	if ast.IsPropertyAssignment(node) {
		if name, _ := secexposure.NameText(node.Name()); name == "typeDefs" || name == "resolvers" {
			return false
		}
	}
	if ast.IsIdentifier(node) || isQuotedPropertyName(node) {
		return limitOptionPattern.Test(node.Text())
	}
	return tsx.ForEachChildUntil(node, namesLimit)
}

// A null reason suppresses reporting, while undefined reports with no contextual reason.
func unboundedDepthReason(options *ast.Node, context *model.SecurityRuleContext, isAsync bool) (reason string, report bool) {
	literal := secexposure.ObjectLiteralOf(options, context.Checker)
	if literal == nil {
		return unseenOptionsReason, true
	}
	if namesLimit(literal) {
		return "", false
	}
	if !secexposure.IsFullyLiteral(literal) {
		return unseenOptionsReason, true
	}
	if isAsync {
		return factoryOptionsReason, true
	}
	if len(secexposure.ProjectSourcesMatching(context.Program.TS, limitLibraryPattern)) != 0 {
		return projectLimitReason, true
	}
	return "", true
}

func checkDepthLimit(node, options *ast.Node, context *model.SecurityRuleContext, isAsync bool) {
	if options == nil {
		return
	}
	if reason, report := unboundedDepthReason(options, context, isAsync); report {
		context.Report(node, depthLimitRuleId, depthLimitMessage, reason, nil)
	}
}

// new ApolloServer({ ... })
func checkServer(node *ast.Node, context *model.SecurityRuleContext) {
	if nodeText(unwrap(node.Expression())) != serverClassName {
		return
	}
	checkDepthLimit(node, astkit.Argument(node, 0), context, false)
}

// checkCall of graphql.ts: createYoga, graphqlHTTP, app.register(mercurius, { ... }) and
// GraphQLModule.forRoot[Async]({ ... }).
func graphqlCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	if isGraphQlModuleCall(call) {
		method, _ := secexposure.MethodName(call)
		checkDepthLimit(call, astkit.Argument(call, 0), context, method == "forRootAsync")
		return
	}
	if factoryName := calleeText(call); factoryName == "createYoga" || factoryName == "graphqlHTTP" {
		checkDepthLimit(call, astkit.Argument(call, 0), context, false)
		return
	}
	if isMercuriusRegistration(call, context) {
		checkDepthLimit(call, astkit.Argument(call, 1), context, false)
	}
}
