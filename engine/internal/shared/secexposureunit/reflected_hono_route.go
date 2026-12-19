// Port of lib/security/exposure/reflected-hono-route.ts.
// Recognize same-file named handlers only for the reflected response rule.
package secexposureunit

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var honoRouteMethods = []string{"get", "post", "put", "patch", "delete", "options", "head", "all", "on", "use"}

var honoRoutePathStart = jsre.MustCompile(`^[/*]`, "")

// unwrap is unwrapExpression of ast-semantics.ts (imported as `unwrap` by the exposure rules): nil stays nil.
func unwrap(node *ast.Node) *ast.Node {
	return sharedmisc.UnwrapExpression(tsx.Unreparse(node))
}

// handlerName returns nil when TypeScript returns undefined.
func handlerName(handler *ast.Node) *ast.Node {
	if ast.IsFunctionDeclaration(handler) {
		return handler.Name()
	}
	if !ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler) {
		return nil
	}
	declaration := tsx.Parent(sharedmisc.OutermostExpression(handler))
	if declaration != nil && ast.IsVariableDeclaration(declaration) &&
		coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) &&
		ast.IsIdentifier(declaration.Name()) {
		return declaration.Name()
	}
	return nil
}

func isHonoRouteRegistration(reference *ast.Node, typeChecker *checker.Checker) bool {
	argument := sharedmisc.OutermostExpression(reference)
	registration := tsx.Parent(argument)
	if registration == nil || !ast.IsCallExpression(registration) {
		return false
	}
	callee := unwrap(registration.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	method, hasMethod := coresyntaxast.StaticMemberName(callee)
	if !hasMethod || method == "" || !slices.Contains(honoRouteMethods, method) {
		return false
	}
	arguments := tsx.Arguments(registration)
	index := slices.IndexFunc(arguments, func(candidate *ast.Node) bool { return tsx.Unreparse(candidate) == argument })
	if index < 0 {
		return false
	}
	if method != "use" {
		pathIndex := 0
		if method == "on" {
			pathIndex = 1
		}
		var path *ast.Node
		if pathIndex < len(arguments) {
			path = unwrap(arguments[pathIndex])
		}
		if index <= pathIndex || path == nil || !ast.IsStringLiteralLike(path) || !honoRoutePathStart.Test(path.Text()) {
			return false
		}
	}

	app := unwrap(callee.Expression())
	if !ast.IsIdentifier(app) {
		return false
	}
	creation := sharedmisc.ConstInitializer(app, typeChecker)
	if creation == nil || !ast.IsNewExpression(creation) {
		return false
	}
	constructor := coresyntaxast.ImportedMember(creation.Expression(), typeChecker)
	return constructor != nil && constructor.Module == "hono" && constructor.Exported != nil && *constructor.Exported == "Hono"
}

// NamedHonoParameterModel returns nil when TypeScript returns undefined.
func NamedHonoParameterModel(receiver *ast.Node, typeChecker *checker.Checker) *model.TaintParameterModel {
	value := unwrap(receiver)
	if value == nil || !ast.IsIdentifier(value) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(value)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsParameterDeclaration(declaration) {
		return nil
	}
	parameters := tsx.Parameters(tsx.Parent(declaration))
	if len(parameters) == 0 || parameters[0] != declaration {
		return nil
	}
	name := handlerName(tsx.Parent(declaration))
	if name == nil {
		return nil
	}
	references := coresyntaxast.ReferencesOf(name, ast.GetSourceFileOfNode(name).AsNode(), typeChecker)
	if slices.ContainsFunc(references, ast.IsAssignmentTarget) {
		return nil
	}
	if slices.ContainsFunc(references, func(use *ast.Node) bool { return isHonoRouteRegistration(use, typeChecker) }) {
		return &model.TaintParameterModel{Declaration: declaration, Container: *taintpath.HonoContext()}
	}
	return nil
}
