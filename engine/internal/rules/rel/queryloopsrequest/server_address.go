package queryloopsrequest

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// A name that says it holds the address of a service: `baseUrl`, `this.host`, `API_ENDPOINT`, `issuer`.
	addressName = jsre.MustCompile(`(?:url|uri|host|endpoint|issuer|origin)$`, "i")
	// Modules that only work on a server.
	serverModule = jsre.MustCompile(`^(?:node:.+|fs|fs/promises|child_process|net|tls|dns|server-only|next/server|next/headers|@prisma/client|ioredis|mongoose|mongodb|pg|mysql2|typeorm|express|fastify|@nestjs/(?:common|core))$`, "")
	// Environment variables that frameworks copy into browser bundles.
	publicVariable = jsre.MustCompile(`^(?:NEXT_PUBLIC_|VITE_|PUBLIC_|REACT_APP_|EXPO_PUBLIC_|NUXT_PUBLIC_)`, "")
	// Only a credential proves a server: bundlers copy plain settings into browser code under any name.
	secretVariable = jsre.MustCompile(`(?:^|_)(?:KEY|SECRET|TOKEN|PASSWORD)(?:_|$)`, "")
)

// configuredAddress reports a request URL that starts with a value named as a service address, so the project
// takes the host from its configuration or data: `${config.baseUrl}/token`, `webhook.url`, `new URL(endpoint)`.
func configuredAddress(argument *ast.Node, context *rule.Context, depth int) bool {
	url := sharedmisc.UnwrapExpression(argument)
	if depth > 2 {
		return false
	}
	switch {
	case ast.IsTemplateExpression(url):
		template := url.AsTemplateExpression()
		head := template.Head.Text()
		if head != "" {
			// `https://accounts.example.${region}/token`: the scheme and the first host label are fixed.
			return remoteOrigin.Test(head+"example.com/") && strings.HasSuffix(head, ".")
		}
		return len(template.TemplateSpans.Nodes) > 0 &&
			configuredAddress(template.TemplateSpans.Nodes[0].AsTemplateSpan().Expression, context, depth+1)
	case ast.IsNewExpression(url):
		constructor := url.Expression()
		arguments := tsx.Arguments(url)
		return ast.IsIdentifier(constructor) && constructor.Text() == "URL" && len(arguments) == 1 &&
			configuredAddress(arguments[0], context, depth+1)
	}
	name := url
	if ast.IsPropertyAccessExpression(url) {
		name = url.Name()
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	if initializer := sharedmisc.ConstInitializer(url, context.Checker); ast.IsIdentifier(url) && initializer != nil {
		// A constant holding a path, such as `const url = "/api"`, is not an address.
		if ast.IsStringLiteralLike(initializer) {
			// Inside a template the text after it decides the host, which explicitRemoteURL judges.
			return depth == 0 && explicitRemoteURL(url, context)
		}
		if ast.IsTemplateExpression(initializer) && strings.HasPrefix(initializer.AsTemplateExpression().Head.Text(), "/") {
			return false
		}
	}
	return addressName.Test(name.Text())
}

// privateVariable reports `process.env.NAME` or `env.NAME` for a credential that never reaches a browser bundle.
func privateVariable(node *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(node) {
		return false
	}
	owner := node.Expression()
	if ast.IsPropertyAccessExpression(owner) && ast.IsIdentifier(owner.Expression()) && owner.Expression().Text() == "process" {
		owner = owner.Name()
	}
	name := node.Name().Text()
	return ast.IsIdentifier(owner) && owner.Text() == "env" && secretVariable.Test(name) && !publicVariable.Test(name)
}

func readsServerValue(node *ast.Node) bool {
	if privateVariable(node) {
		return true
	}
	if ast.IsPropertyAccessExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "Buffer" {
		return true
	}
	return tsx.ForEachChildUntil(node, readsServerValue)
}

// showsServerCode reports code that could not work in a browser: its file imports a server module, or the function
// that sends the request reads a credential variable or uses Node's Buffer.
func showsServerCode(call *ast.Node, context *rule.Context) bool {
	if sharedmisc.HasUseClientDirective(context.File) {
		return false
	}
	for _, statement := range tsx.Statements(context.File.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if clause := declaration.ImportClause; clause != nil && clause.AsImportClause().PhaseModifier == ast.KindTypeKeyword {
			continue
		}
		if ast.IsStringLiteral(declaration.ModuleSpecifier) && serverModule.Test(declaration.ModuleSpecifier.Text()) {
			return true
		}
	}
	function := coresyntaxast.EnclosingFunction(call)
	if function == nil {
		return false
	}
	functions := serverFunctions.InFile(context, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	reads, known := functions[function]
	if !known {
		reads = readsServerValue(function)
		functions[function] = reads
	}
	return reads
}

// serverFunctions remembers which functions read a server value, for the other requests they send.
var serverFunctions = rule.NewKey[map[*ast.Node]bool]("queryloopsrequest.server-functions")
