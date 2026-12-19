// Port of lib/security/exposure/hono-apps.ts.
package exposurecors

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var honoModule = jsre.MustCompile(`^hono(?:\/|$)`, "")

// app in app.onError(...) is a new Hono() from the hono package.
func isHonoApp(receiver *ast.Node, context *model.SecurityRuleContext) bool {
	node := unwrap(receiver)
	if !ast.IsIdentifier(node) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	initializer := unwrap(symbol.ValueDeclaration.Initializer())
	if initializer == nil || !ast.IsNewExpression(initializer) {
		return false
	}
	constructor := unwrap(initializer.Expression())
	binding := securitybindings.ImportedFrom(constructor, context.Checker)
	return binding != nil && honoModule.Test(binding.Module)
}

func isHonoRegistration(candidate *ast.Node, context *model.SecurityRuleContext) bool {
	handler := sharedmisc.OutermostExpression(candidate)
	registration := tsx.Parent(handler)
	if !ast.IsCallExpression(registration) || argument(registration, 0) != handler {
		return false
	}
	method, _ := secexposure.MethodName(registration)
	callee := tsx.Unreparse(registration.Expression())
	return method == "onError" && ast.IsPropertyAccessExpression(callee) && isHonoApp(callee.Expression(), context)
}

func localHandlerName(handler *ast.Node) *ast.Node {
	if ast.IsFunctionDeclaration(handler) {
		return handler.Name()
	}
	if !ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler) {
		return nil
	}
	value := sharedmisc.OutermostExpression(handler)
	parent := tsx.Parent(value)
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == value &&
		coresyntaxast.HasBitFlag(tsx.Parent(parent).Flags, ast.NodeFlagsConst) && ast.IsIdentifier(parent.Name()) {
		return parent.Name()
	}
	return nil
}

// A direct registration can pass the callback itself or a local immutable binding.
func IsHonoErrorHandler(handler *ast.Node, context *model.SecurityRuleContext) bool {
	if isHonoRegistration(handler, context) {
		return true
	}
	file := ast.GetSourceFileOfNode(handler)
	if !strings.Contains(file.Text(), "onError") {
		return false
	}
	name := localHandlerName(handler)
	if name == nil {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(name, file.AsNode(), context.Checker) {
		if isHonoRegistration(reference, context) {
			return true
		}
	}
	return false
}
