// Port of lib/security/exposure/validation-pipe.ts.
// nest-validation-without-whitelist: a ValidationPipe that keeps properties the DTO does not
// declare.
package exposureprototype

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// ValidationPipeNamespace is the `import * as` namespace of validation-pipe.ts (its `checks` export). Registered in
// register.go.
var ValidationPipeNamespace model.SecurityCheckModule

const validationPipeRuleId = "nest-validation-without-whitelist"
const nestCommon = "@nestjs/common"
const validationPipe = "ValidationPipe"
const validationPipeMessage = "This `ValidationPipe` keeps properties that the DTO does not declare, so extra fields reach your handlers. Set `whitelist: true` (and `forbidNonWhitelisted: true` to reject them)."
const validationPipeStripsMessage = "This `ValidationPipe` strips undeclared properties. Set `forbidNonWhitelisted: true` to reject requests containing them."
const validationPipeUnrejectedReason = "Unknown properties are stripped but not rejected; set `forbidNonWhitelisted: true` to reject them."

func isValidationPipe(expression *ast.Node, context *model.SecurityRuleContext) bool {
	callee := unwrap(expression)
	if ast.IsIdentifier(callee) {
		binding := securitybindings.ImportedFrom(callee, context.Checker)
		return binding != nil && binding.Module == nestCommon && binding.Exported != nil && *binding.Exported == validationPipe
	}
	member, ok := coresyntaxast.MemberAccess(callee)
	if !ok || member.Name != validationPipe {
		return false
	}
	receiver := unwrap(member.Receiver)
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if !ast.IsNamespaceImport(declaration) || declaration.Parent.IsTypeOnly() {
		return false
	}
	specifier := declaration.Parent.Parent.ModuleSpecifier()
	return ast.IsStringLiteral(specifier) && specifier.Text() == nestCommon
}

func validationPipeCheck(node *ast.Node, context *model.SecurityRuleContext) {
	if !isValidationPipe(node.Expression(), context) {
		return
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		context.Report(node, validationPipeRuleId, validationPipeMessage, "", nil)
		return
	}
	options := sharedmisc.SingleUseConstValue(arguments[0], context.Checker, nil)
	if options == nil || !ast.IsObjectLiteralExpression(options) || !secexposure.IsFullyLiteral(options) {
		return
	}
	whitelist, unknown := secexposure.EffectiveDataProperty(options, "whitelist")
	if whitelist == nil && !unknown || whitelist != nil && secexposure.IsFalse(whitelist.Value) {
		context.Report(node, validationPipeRuleId, validationPipeMessage, "", nil)
		return
	}
	if whitelist == nil || !secexposure.IsTrue(whitelist.Value) {
		return
	}
	forbid, forbidUnknown := secexposure.EffectiveDataProperty(options, "forbidNonWhitelisted")
	if forbid == nil && !forbidUnknown || forbid != nil && secexposure.IsFalse(forbid.Value) {
		context.Report(node, validationPipeRuleId, validationPipeStripsMessage, validationPipeUnrejectedReason, nil)
	}
}
