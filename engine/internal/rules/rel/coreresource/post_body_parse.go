package coreresource

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A malformed body can reject the handler. The framework may still handle that rejection.
func parsesRawPostBody(parse *ast.Node, context *rule.Context) bool {
	if context.Checker == nil || context.Program == nil || len(tsx.Arguments(parse)) != 1 {
		return false
	}
	handler := coresyntaxast.EnclosingFunction(parse)
	if handler == nil || !ast.IsFunctionDeclaration(handler) || !ast.IsSourceFile(handler.Parent) ||
		handler.Name() == nil || handler.Name().Text() != "POST" || !isAsync(handler) ||
		handler.AsFunctionDeclaration().AsteriskToken != nil || !requestsources.IsNextRouteHandler(handler) {
		return false
	}
	parameters := tsx.Parameters(handler)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) || parameters[0].Initializer() != nil {
		return false
	}
	input := tsx.Arguments(parse)[0]
	statement := postParseStatement(parse, input)
	if statement == nil || statement.Parent != handler.Body() {
		return false
	}
	// An intervening statement may already have validated the text.
	if ast.IsIdentifier(input) {
		declaration := localDeclaration(input, context.Checker)
		statements := tsx.Statements(handler.Body())
		index := slices.Index(statements, statement)
		if index <= 0 || declaration == nil || !ast.IsVariableDeclaration(declaration) ||
			!ast.IsIdentifier(declaration.Name()) || !coresyntaxast.IsConstDeclaration(declaration) ||
			declaringStatement(declaration) != statements[index-1] {
			return false
		}
		input = declaration.Initializer()
	}
	if input == nil || !ast.IsAwaitExpression(input) || !ast.IsCallExpression(input.Expression()) {
		return false
	}
	read := input.Expression()
	callee := read.Expression()
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "text" ||
		ast.IsOptionalChain(read) || len(tsx.Arguments(read)) != 0 || !ast.IsIdentifier(callee.Expression()) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(parameters[0].Name(), handler.Body(), context.Checker)
	if len(uses) == 0 || uses[0] != callee.Expression() {
		return false
	}
	signature := context.Checker.GetResolvedSignature(read)
	if signature == nil || signature.Declaration() == nil || !nativePostInterface(signature.Declaration().Parent, "Body", context) {
		return false
	}
	// A custom request can borrow Body["text"] without reading the incoming body.
	symbol := context.Checker.GetTypeAtLocation(callee.Expression()).Symbol()
	return symbol != nil && slices.ContainsFunc(symbol.Declarations, func(declaration *ast.Node) bool {
		return nativePostInterface(declaration, "Request", context)
	}) && servedPostRoute(context)
}

// An app/route.ts under a shared directory can be called solely through a wrapper.
func servedPostRoute(context *rule.Context) bool {
	files := context.FS()
	file := system.NormalizeSlashes(context.File.FileName())
	if !sharedmisc.PackageUsesNext(files, file) {
		return false
	}
	scoped := frontendlifecycle.PackagePath(files, file)
	if strings.HasPrefix(scoped, "src/app/") {
		// Next ignores src/app when app exists at the package root.
		if files.DirectoryExists(strings.TrimSuffix(file, scoped) + "app") {
			return false
		}
		scoped = strings.TrimPrefix(scoped, "src/")
	}
	if !strings.HasPrefix(scoped, "app/") || strings.Contains(scoped, "/_") ||
		strings.Contains(scoped, "/@") || strings.Contains(scoped, "/(.") {
		return false
	}
	switch scoped[strings.LastIndexByte(scoped, '/')+1:] {
	case "route.ts", "route.tsx", "route.js", "route.jsx":
		return true
	}
	return false
}

func nativePostInterface(node *ast.Node, name string, context *rule.Context) bool {
	return node != nil && ast.IsInterfaceDeclaration(node) && node.Name() != nil && node.Name().Text() == name &&
		reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(node))
}

// A truthiness check skips an empty body but admits any nonempty malformed text.
func postParseStatement(value, input *ast.Node) *ast.Node {
	if ast.IsPropertyAccessExpression(value.Parent) && value.Parent.Expression() == value {
		value = value.Parent
	}
	if ast.IsConditionalExpression(value.Parent) {
		branch := value.Parent.AsConditionalExpression()
		if branch.WhenTrue != value || !ast.IsIdentifier(input) || !ast.IsIdentifier(branch.Condition) || branch.Condition.Text() != input.Text() {
			return nil
		}
		value = value.Parent
	}
	if ast.IsVariableDeclaration(value.Parent) && value.Parent.Initializer() == value {
		return declaringStatement(value.Parent)
	}
	if ast.IsReturnStatement(value.Parent) {
		return value.Parent
	}
	return nil
}
