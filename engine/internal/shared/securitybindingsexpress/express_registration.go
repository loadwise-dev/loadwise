// Port of lib/security/express-registration.ts.
package securitybindingsexpress

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/injection"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var expressFactories = map[string]bool{"*": true, "default": true, "Router": true}

// ExpressRouterFactory is expressRouterFactory of express-registration.ts. Nil stands for undefined.
func ExpressRouterFactory(receiver *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	var found *ast.Node
	injection.CreatedBy(
		receiver,
		func(factory *ast.Node) bool {
			if !ast.IsCallExpression(factory) {
				return false
			}
			binding := context.LibraryCall(factory)
			if binding == nil || binding.Module == nil || *binding.Module != "express" || !expressFactories[injection.CalledExport(binding)] {
				return false
			}
			found = factory
			return true
		},
		context.Checker,
		0,
	)
	return found
}

// IsExpressRegistration is isExpressRegistration of express-registration.ts.
func IsExpressRegistration(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	return ast.IsPropertyAccessExpression(callee) && ExpressRouterFactory(tsx.Unreparse(callee.Expression()), context) != nil
}

var responseChain = map[string]bool{"status": true, "type": true, "set": true, "header": true}

type packageTypeTest = func(node *ast.Node, packages []string, typeNames []string) bool

// packageTypeTests holds the per-file isPackageType of the security rule context (createPackageTypeChecker).
var packageTypeTests = rule.NewKey[packageTypeTest]("securitybindingsexpress.isPackageType")

// isPackageType is context.isPackageType of the security rule context.
// TODO(H-model): SecurityRuleContext has no IsPackageType member, so the test is created here, once per file.
func isPackageType(context *model.SecurityRuleContext, node *ast.Node, packages []string, typeNames []string) bool {
	test := packageTypeTests.InFile(context.Context, func() packageTypeTest {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return test(node, packages, typeNames)
}

// IsHttpResponse is isHttpResponse of express-registration.ts.
func IsHttpResponse(expression *ast.Node, context *model.SecurityRuleContext) bool {
	receiver := securitybindings.StripExpression(expression)
	for ast.IsCallExpression(receiver) &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(receiver.Expression())) &&
		responseChain[tsx.Unreparse(receiver.Expression()).Name().Text()] {
		receiver = securitybindings.StripExpression(tsx.Unreparse(tsx.Unreparse(receiver.Expression()).Expression()))
	}
	if isPackageType(context, receiver, []string{"express", "fastify"}, []string{"Response", "FastifyReply"}) {
		return true
	}
	if !ast.IsIdentifier(receiver) {
		return false
	}
	var parameter *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(receiver); symbol != nil {
		parameter = symbol.ValueDeclaration
	}
	if parameter == nil || !ast.IsParameterDeclaration(parameter) {
		return false
	}
	handler := tsx.Parent(parameter)
	if !(ast.IsArrowFunction(handler) || ast.IsFunctionExpression(handler)) {
		return false
	}
	parameters := tsx.Parameters(handler)
	if len(parameters) < 2 || parameters[1] != parameter {
		return false
	}
	registration := tsx.Parent(handler)
	return ast.IsCallExpression(registration) &&
		argumentsInclude(registration, handler) &&
		IsExpressRegistration(registration, context)
}

// argumentsInclude is `call.arguments.includes(node)`.
func argumentsInclude(call *ast.Node, node *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		if tsx.Unreparse(argument) == node {
			return true
		}
	}
	return false
}
