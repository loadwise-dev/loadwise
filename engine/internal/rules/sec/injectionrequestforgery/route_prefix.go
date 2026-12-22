// Port of lib/security/request-forgery/route-prefix.ts.
// Whether the route that serves a request handler starts with a fixed literal path segment, so the
// request's own path begins with `/` and that segment and cannot name another host. A first segment
// that is a parameter, wildcard or pattern, or a prefix that cannot be resolved to a string, says
// nothing.
package injectionrequestforgery

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var nestRequestDecorators = stringSet([]string{"Req", "Request"})
var nestRouteDecorators = stringSet([]string{"Get", "Post", "Put", "Patch", "Delete", "All", "Head", "Options"})

// Not `use`: a middleware sees the path with its mount point removed.
var expressRouteMethods = stringSet([]string{"get", "post", "put", "patch", "delete", "all", "head", "options"})

const maxAliasDepth = 4

// A literal segment: not a `:param`, a `*` wildcard or a `(pattern)` group, and with nothing that
// reads as a backslash or an encoded separator.
var fixedSegmentPattern = jsre.MustCompile(`^[\w.~-][\w.~-]*$`, "")

// The string an expression always holds: a literal, a const initialised with one, or a string enum
// member, followed across imports. ok is false where the TypeScript returns undefined.
func literalString(expression *ast.Node, typeChecker *checker.Checker, depth int) (text string, ok bool) {
	value := strip(expression)
	if value == nil || depth > maxAliasDepth {
		return "", false
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	var reference *ast.Node
	if ast.IsPropertyAccessExpression(value) {
		reference = value.Name()
	} else if ast.IsIdentifier(value) {
		reference = value
	}
	if reference == nil {
		return "", false
	}
	symbol := typeChecker.GetSymbolAtLocation(reference)
	if symbol != nil && coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return "", false
	}
	declaration := symbol.ValueDeclaration
	if ast.IsEnumMember(declaration) {
		return literalString(declaration.Initializer(), typeChecker, depth+1)
	}
	if ast.IsVariableDeclaration(declaration) &&
		coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) &&
		ast.IsIdentifier(declaration.Name()) {
		return literalString(declaration.Initializer(), typeChecker, depth+1)
	}
	return "", false
}

// segmentsOf is `path.split('/').filter((segment) => segment !== ”)`.
func segmentsOf(path string) []string {
	segments := []string{}
	for _, segment := range strings.Split(path, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	return segments
}

func isFixedSegment(segment string) bool {
	return fixedSegmentPattern.Test(segment) && !strings.HasPrefix(segment, ":")
}

// decoratorMatch is `{ name, call }`.
type decoratorMatch struct {
	name string
	call *ast.Node
}

func decoratorArgument(declaration *ast.Node, names map[string]bool, typeChecker *checker.Checker) *decoratorMatch {
	if !ast.CanHaveDecorators(declaration) {
		return nil
	}
	for _, decorator := range declaration.Decorators() {
		call := tsx.Unreparse(decorator.Expression())
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
			continue
		}
		binding := securitybindings.ImportedFrom(tsx.Unreparse(call.Expression()), typeChecker)
		if binding != nil && binding.Module == "@nestjs/common" && binding.Exported != nil && *binding.Exported != "" && names[*binding.Exported] {
			return &decoratorMatch{name: *binding.Exported, call: call}
		}
	}
	return nil
}

func nestFirstSegmentFixed(method *ast.Node, typeChecker *checker.Checker) bool {
	route := decoratorArgument(method, nestRouteDecorators, typeChecker)
	var controller *decoratorMatch
	if ast.IsClassLike(tsx.Parent(method)) {
		controller = decoratorArgument(tsx.Parent(method), map[string]bool{"Controller": true}, typeChecker)
	}
	if route == nil || controller == nil {
		return false
	}
	controllerArgument := astkit.RawArgument(controller.call, 0)
	routeArgument := astkit.RawArgument(route.call, 0)
	controllerPath, controllerKnown := "", true
	if controllerArgument != nil {
		value := strip(controllerArgument)
		if ast.IsObjectLiteralExpression(value) {
			var pathValue *ast.Node
			for _, property := range value.Properties() {
				if ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Name()) && property.Name().Text() == "path" {
					pathValue = property.Initializer()
					break
				}
			}
			controllerPath, controllerKnown = literalString(pathValue, typeChecker, 0)
		} else {
			controllerPath, controllerKnown = literalString(value, typeChecker, 0)
		}
	}
	if !controllerKnown {
		return false
	}
	routePath, routeKnown := "", true
	if routeArgument != nil {
		routePath, routeKnown = literalString(routeArgument, typeChecker, 0)
	}
	if !routeKnown {
		return false
	}
	segments := segmentsOf(controllerPath + "/" + routePath)
	return len(segments) > 0 && isFixedSegment(segments[0])
}

func expressRouteCall(handler *ast.Node) *ast.Node {
	call := tsx.Parent(handler)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return nil
	}
	if expressRouteMethods[tsx.Unreparse(call.Expression()).Name().Text()] {
		return call
	}
	return nil
}

func expressFirstSegmentFixed(handler *ast.Node) bool {
	call := expressRouteCall(handler)
	if call == nil {
		return false
	}
	path := astkit.RawArgument(call, 0)
	if path == nil || path == handler {
		return false
	}
	// Koa and Express also take a list of paths; every one must begin with a literal segment.
	paths := []*ast.Node{path}
	if ast.IsArrayLiteralExpression(path) {
		paths = append([]*ast.Node{}, path.Elements()...)
	}
	if len(paths) == 0 {
		return false
	}
	for _, item := range paths {
		if !ast.IsStringLiteralLike(item) || !startsWithFixedSegment(item.Text()) {
			return false
		}
	}
	return true
}

func startsWithFixedSegment(path string) bool {
	segments := segmentsOf(path)
	return len(segments) > 0 && isFixedSegment(segments[0])
}

// The request object of a route handler: an Express route callback's first parameter, or a Nest
// handler parameter decorated with `@Req()`. Other parameters (`@Query()`, `@Body()`) carry user data.
func isHandlerRequestParameter(parameter *ast.Node, typeChecker *checker.Checker) bool {
	handler := tsx.Parent(parameter)
	if ast.IsMethodDeclaration(handler) {
		return decoratorArgument(parameter, nestRequestDecorators, typeChecker) != nil
	}
	if !ast.IsFunctionLike(handler) {
		return false
	}
	parameters := tsx.Parameters(handler)
	return len(parameters) > 0 && parameters[0] == parameter && expressRouteCall(handler) != nil
}

// The handler function that `node` runs in and whose route begins with a fixed segment, when it
// is the function that owns the request parameter `request`.
func routeStartsWithFixedSegment(node *ast.Node, request *ast.Node, typeChecker *checker.Checker) bool {
	var requestSymbol *ast.Symbol
	if ast.IsIdentifier(request) {
		requestSymbol = typeChecker.GetSymbolAtLocation(request)
	}
	if requestSymbol == nil || requestSymbol.ValueDeclaration == nil {
		return false
	}
	declaration := requestSymbol.ValueDeclaration
	if !ast.IsParameterDeclaration(declaration) || !isHandlerRequestParameter(declaration, typeChecker) {
		return false
	}
	var handler *ast.Node
	if ast.IsFunctionLike(tsx.Parent(declaration)) {
		handler = tsx.Parent(declaration)
	}
	if handler == nil || tsx.FindAncestor(node, func(ancestor *ast.Node) bool { return ancestor == handler }) == nil {
		return false
	}
	if ast.IsMethodDeclaration(handler) {
		return nestFirstSegmentFixed(handler, typeChecker)
	}
	return expressFirstSegmentFixed(handler)
}
