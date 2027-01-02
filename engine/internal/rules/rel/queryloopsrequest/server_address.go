package queryloopsrequest

import (
	"path"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// A name that says it holds the address of a service: `baseUrl`, `this.host`, `API_ENDPOINT`, `issuer`.
	addressName = jsre.MustCompile(`(?:url|uri|host|endpoint|issuer|origin)$`, "i")
	// Modules that only work on a server.
	serverCoreModule = jsre.MustCompile(`^(?:node:.+|fs|fs/promises|child_process|net|tls|dns)$`, "")
	serverModule     = jsre.MustCompile(`^(?:server-only|next/server|next/headers|@prisma/client|ioredis|mongoose|mongodb|pg|mysql2|typeorm|express|fastify|@nestjs/(?:common|core))$`, "")
	// Environment variables that frameworks copy into browser bundles.
	publicVariable = jsre.MustCompile(`^(?:NEXT_PUBLIC_|VITE_|PUBLIC_|REACT_APP_|EXPO_PUBLIC_|NUXT_PUBLIC_)`, "")
	// Only a credential proves a server: bundlers copy plain settings into browser code under any name.
	secretVariable = jsre.MustCompile(`(?:^|_)(?:KEY|SECRET|TOKEN|PASSWORD)(?:_|$)`, "")
)

// Removing just a trailing slash preserves the configured origin. Other replacements can change the host.
func addressBeforeSlashTrim(expression *ast.Node) *ast.Node {
	call := sharedmisc.UnwrapExpression(expression)
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || !isMethodCall(call) {
		return expression
	}
	method := tsx.Unreparse(call.Expression())
	args := tsx.Arguments(call)
	if method.Name().Text() == "replace" && len(args) == 2 &&
		ast.IsRegularExpressionLiteral(args[0]) && args[0].Text() == `/\/$/` &&
		ast.IsStringLiteralLike(args[1]) && args[1].Text() == "" {
		return method.Expression()
	}
	return expression
}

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
			configuredAddress(addressBeforeSlashTrim(template.TemplateSpans.Nodes[0].AsTemplateSpan().Expression), context, depth+1)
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

// A client may import server actions. Require a directly declared configuration
// constant from a server-only module, never a callable or re-export.
func usesServerOnlyValue(node *ast.Node, context *rule.Context) bool {
	if ast.IsTypeNode(node) || ast.IsFunctionLike(node) {
		return false
	}
	if !ast.IsIdentifier(node) {
		return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
			return usesServerOnlyValue(child, context)
		})
	}
	if sharedmisc.IsPropertyNamePosition(node) {
		return false
	}
	symbol := sharedmisc.SymbolOf(node, context.Checker)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	binding := symbol.Declarations[0]
	if !ast.IsImportSpecifier(binding) || binding.IsTypeOnly() {
		return false
	}
	clause := tsx.Parent(tsx.Parent(binding))
	if clause.IsTypeOnly() {
		return false
	}
	module := context.Checker.GetSymbolAtLocation(tsx.Parent(clause).ModuleSpecifier())
	if module == nil || len(module.Declarations) != 1 || !ast.IsSourceFile(module.Declarations[0]) {
		return false
	}
	source := module.Declarations[0].AsSourceFile()
	if source.IsDeclarationFile || !importsServerOnly(source) || sharedmisc.HasUseServerDirective(source) {
		return false
	}
	value := context.Checker.GetAliasedSymbol(symbol)
	if value == nil || len(value.Declarations) != 1 {
		return false
	}
	declaration := value.Declarations[0]
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) || ast.GetSourceFileOfNode(declaration) != source {
		return false
	}
	initializer := sharedmisc.ConstInitializer(declaration.Name(), context.Checker)
	return initializer != nil && (ast.IsStringLiteralLike(initializer) || privateVariable(initializer))
}

var serverImports = rule.NewKey[bool]("queryloopsrequest.server-imports")

// A monorepo's root tsconfig can omit the Worker types from a nested package.
// Use its deployment manifest only for the exact module it loads.
func wranglerEntrypoint(context *rule.Context) bool {
	files := context.FS()
	root := schema.FindProjectRoot(files, context.FileName())
	config := ""
	for _, filename := range []string{"wrangler.jsonc", "wrangler.json", "wrangler.toml"} {
		candidate := tspath.CombinePaths(root, filename)
		if !files.FileExists(candidate) {
			continue
		}
		if config != "" || filename == "wrangler.toml" {
			return false
		}
		config = candidate
	}
	if config == "" {
		return false
	}
	text, ok := files.ReadFile(config)
	if !ok {
		return false
	}
	value, diagnostics := tsoptions.ParseConfigFileTextToJson(config, tspath.Path(config), text)
	object, ok := value.(*collections.OrderedMap[string, any])
	if len(diagnostics) != 0 || !ok || object == nil {
		return false
	}
	field := func(key string) string {
		raw, _ := object.Get(key)
		text, _ := raw.(string)
		return text
	}
	main := field("main")
	_, err := time.Parse(time.DateOnly, field("compatibility_date"))
	return err == nil && strings.TrimSpace(field("name")) != "" && !slices.Contains(strings.Split(main, "/"), "..") &&
		path.Clean(main) == rule.RelativePosix(root, context.FileName())
}

// Worker types can be shared across a project. Require the actual HTTP entry
// point in this module before treating its local helpers as server code.
func exportsWorkerFetch(statement *ast.Node, context *rule.Context) bool {
	if statement.AsExportAssignment().IsExportEquals {
		return false
	}
	entry := sharedmisc.UnwrapExpression(statement.Expression())
	if !ast.IsObjectLiteralExpression(entry) {
		return false
	}
	member, unknown := coresyntaxast.EffectiveProperty(entry, "fetch", nil, 0)
	if unknown || member == nil || !ast.IsMethodDeclaration(member) ||
		member.AsMethodDeclaration().AsteriskToken != nil || !coresyntaxast.IsAsyncFunction(member) {
		return false
	}
	globalType := func(parameter *ast.Node, name string) bool {
		annotation := tsx.DeclaredType(parameter)
		return annotation != nil && ast.IsTypeReferenceNode(annotation) &&
			coresyntaxast.IsUnshadowedGlobal(annotation.AsTypeReferenceNode().TypeName, name, context.Checker)
	}
	parameters := tsx.Parameters(member)
	if len(parameters) != 3 || !globalType(parameters[0], "Request") || !globalType(parameters[2], "ExecutionContext") {
		return false
	}
	return (context.Program.Options != nil && slices.Contains(context.Program.Options.Types, "@cloudflare/workers-types")) ||
		wranglerEntrypoint(context)
}

func hasServerEntryOrImport(context *rule.Context) bool {
	requiresCore := func(value *ast.Node) bool {
		if value == nil || !ast.IsCallExpression(value) || !coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(value.Expression()), "require", context.Checker) {
			return false
		}
		// Module binding resolution strips node: and maps @types packages to their runtime names.
		arguments := tsx.Arguments(value)
		if len(arguments) != 1 {
			return false
		}
		module := tsx.Unreparse(arguments[0])
		return ast.IsStringLiteralLike(module) && serverCoreModule.Test(module.Text())
	}
	requiresCoreBinding := func(declaration *ast.Node) bool {
		return requiresCore(declaration.Initializer())
	}
	for _, statement := range tsx.Statements(context.File.AsNode()) {
		if ast.IsExportAssignment(statement) && exportsWorkerFetch(statement, context) {
			return true
		}
		if ast.IsVariableStatement(statement) {
			declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
			if slices.ContainsFunc(declarations, requiresCoreBinding) {
				return true
			}
			continue
		}
		if ast.IsExpressionStatement(statement) && requiresCore(statement.Expression()) {
			return true
		}
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if clause := declaration.ImportClause; clause != nil && clause.AsImportClause().PhaseModifier == ast.KindTypeKeyword {
			continue
		}
		module := declaration.ModuleSpecifier
		if ast.IsStringLiteral(module) && (serverCoreModule.Test(module.Text()) || serverModule.Test(module.Text())) {
			return true
		}
	}
	return false
}

// showsServerCode reports code that could not work in a browser: its file imports a server module, or the function
// that sends the request reads a credential variable or uses Node's Buffer.
func showsServerCode(call *ast.Node, context *rule.Context) bool {
	if sharedmisc.HasUseClientDirective(context.File) {
		return false
	}
	if serverImports.InFile(context, func() bool { return hasServerEntryOrImport(context) }) {
		return true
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
	return reads || usesServerOnlyValue(call, context)
}

// serverFunctions remembers which functions read a server value, for the other requests they send.
var serverFunctions = rule.NewKey[map[*ast.Node]bool]("queryloopsrequest.server-functions")
