package injectionrequestforgery

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const remixRoutesFolder = "/app/routes/"

var remixHandlerNames = jskit.SetOf("loader", "action")

// isOwnRemixRoutePath reports whether `lead` is the path of the request that a Remix route file serves, and the file
// name fixes the first segment of that path. `routes/_authenticated+/t.$teamUrl+/documents.$id.tsx` serves `/t/...`,
// so its path cannot begin with `//host`.
func isOwnRemixRoutePath(site *ast.Node, lead *ast.Node, typeChecker *checker.Checker) bool {
	if !remixRouteStartsFixed(ast.GetSourceFileOfNode(site).FileName()) {
		return false
	}
	handler := enclosingRemixHandler(site)
	pathname := unreplacedPath(followConst(lead, typeChecker), typeChecker)
	if handler == nil || !ast.IsPropertyAccessExpression(pathname) || pathname.Name().Text() != "pathname" {
		return false
	}
	url := constDeclaration(strip(pathname.Expression()), typeChecker)
	return url != nil && isUrlOfRequest(strip(url.Initializer()), handler, typeChecker) && !changesUrl(url, typeChecker)
}

// remixRouteStartsFixed reads a file route name: folders and dots separate segments, a leading `_` marks a layout
// without a segment, `$` a parameter, and a `+` folder suffix only groups files.
func remixRouteStartsFixed(fileName string) bool {
	_, route, found := strings.Cut(fileName, remixRoutesFolder)
	if !found {
		return false
	}
	segments := strings.Split(strings.ReplaceAll(strings.ReplaceAll(route, "+/", "."), "/", "."), ".")
	for _, segment := range segments[:len(segments)-1] {
		if !strings.HasPrefix(segment, "_") {
			return segment != "index" && isFixedSegment(segment)
		}
	}
	return false
}

// enclosingRemixHandler is the exported `loader` or `action` function that node runs in, or nil.
func enclosingRemixHandler(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		if ast.IsFunctionDeclaration(ancestor) {
			return isExportedHandler(ancestor.Name(), ancestor)
		}
		declaration := tsx.Parent(ancestor)
		if !ast.IsFunctionLike(ancestor) || !ast.IsVariableDeclaration(declaration) {
			return false
		}
		statement := tsx.FindAncestor(declaration, ast.IsVariableStatement)
		return statement != nil && isExportedHandler(declaration.Name(), statement)
	})
}

func isExportedHandler(name *ast.Node, statement *ast.Node) bool {
	return name != nil && ast.IsIdentifier(name) && remixHandlerNames[name.Text()] &&
		ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)
}

func constDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(identifier) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) ||
		!coresyntaxast.IsImmutableVariable(symbol.ValueDeclaration) {
		return nil
	}
	return symbol.ValueDeclaration
}

func followConst(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if declaration := constDeclaration(value, typeChecker); declaration != nil && declaration.Initializer() != nil {
		return strip(declaration.Initializer())
	}
	return value
}

// unreplacedPath is the receiver of `path.replace('/old', '/new')`, or value itself. A pattern that begins with a slash
// matches at the start of the path or after the first segment, and a local path takes its place, so neither can leave
// two slashes in front.
func unreplacedPath(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(value) || len(tsx.Arguments(value)) != 2 {
		return value
	}
	callee := tsx.Unreparse(value.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "replace" {
		return value
	}
	pattern, replacement := strip(astkit.RawArgument(value, 0)), strip(astkit.RawArgument(value, 1))
	if !startsWithSlashPattern(pattern) || !taintpath.BeginsLocalPath(literalHead(replacement)) {
		return value
	}
	return unreplacedPath(strip(callee.Expression()), typeChecker)
}

func startsWithSlashPattern(pattern *ast.Node) bool {
	if ast.IsRegularExpressionLiteral(pattern) {
		return strings.HasPrefix(pattern.Text(), `/\/`) && !strings.Contains(pattern.Text(), "|")
	}
	return strings.HasPrefix(literalHead(pattern), "/")
}

// literalHead is the fixed text that a string or template begins with.
func literalHead(value *ast.Node) string {
	if ast.IsStringLiteralLike(value) {
		return value.Text()
	}
	if ast.IsTemplateExpression(value) {
		return value.AsTemplateExpression().Head.Text()
	}
	return ""
}

// isUrlOfRequest accepts `new URL(request.url)` for the request that Remix hands to the route's own handler.
func isUrlOfRequest(value *ast.Node, handler *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsNewExpression(value) || len(tsx.Arguments(value)) != 1 || !taintpath.IsUrlConstructor(strip(value.Expression()), typeChecker, "URL") {
		return false
	}
	input := strip(astkit.RawArgument(value, 0))
	if !ast.IsPropertyAccessExpression(input) || input.Name().Text() != "url" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(strip(input.Expression()))
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsBindingElement(symbol.ValueDeclaration) {
		return false
	}
	binding := symbol.ValueDeclaration
	parameters := tsx.Parameters(handler)
	return binding.Name().Text() == "request" && binding.PropertyName() == nil &&
		len(parameters) > 0 && tsx.Parent(tsx.Parent(binding)) == parameters[0]
}

// changesUrl reports whether the parsed URL gets another path or host, or leaves the function's sight.
func changesUrl(declaration *ast.Node, typeChecker *checker.Checker) bool {
	for _, reference := range coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(declaration).AsNode(), typeChecker) {
		member := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(member) || ast.IsAssignmentTarget(member) {
			return true
		}
	}
	return false
}
