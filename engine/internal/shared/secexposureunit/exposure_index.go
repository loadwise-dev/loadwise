// Port of lib/security/exposure/index.ts.
// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
package secexposureunit

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/sec"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptoplaintext"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/depsexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/exposurecors"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/exposureprototype"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/scopedrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// ruleContextCheck adapts a check that takes the plain rule context (the files of depsexposure) to the signature the
// index tables hold.
func ruleContextCheck(check func(node *ast.Node, context *rule.Context)) model.SecurityCheck {
	return func(node *ast.Node, context *model.SecurityRuleContext) {
		check(node, context.Context)
	}
}

// exposureModule is `import * as exposure` of analyze.ts: the `checks` table of exposure/index.ts.
func exposureModule() model.SecurityCheckModule {
	table := newCheckTable()
	table.addFrom("BinaryExpression",
		&exposurecors.ErrorResponsesNamespace,
		&exposureprototype.PrototypePollutionNamespace,
		&exposureprototype.ReflectedXssNamespace,
		&exposureprototype.TemplateAutoescapeNamespace,
		&exposurecors.FrontendSecurityNamespace,
		&exposureprototype.TrustBoundaryNamespace,
	)
	table.add("CallExpression", ruleContextCheck(depsexposure.CookiesCheckCall))
	table.addFrom("CallExpression", &exposurecors.CorsNamespace)
	table.add("CallExpression", CorsFrameworksCheckCall, ruleContextCheck(depsexposure.ContentDispositionCheck))
	table.addFrom("CallExpression", &exposurecors.ErrorResponsesNamespace)
	table.add("CallExpression", FrameworkErrorResponsesCheckCall)
	table.addFrom("CallExpression",
		&scopedrizzle.LoggingNamespace,
		&exposureprototype.MassAssignmentNamespace,
		&exposureprototype.PrototypePollutionNamespace,
		&exposureprototype.ReflectedXssNamespace,
	)
	table.add("CallExpression", ReflectedXssFrameworksCheckCall)
	table.addFrom("CallExpression", &exposureprototype.TemplateAutoescapeNamespace, &exposureprototype.XmlNamespace)
	table.add("CallExpression", authcryptoplaintext.JsYamlCheck)
	table.addFrom("CallExpression",
		&exposureprototype.PasswordResponseNamespace,
		&exposurecors.GraphqlNamespace,
		&exposureprototype.UrlSecretsNamespace,
		&exposureprototype.WebhookVerificationNamespace,
		&exposurecors.FrontendSecurityNamespace,
	)
	table.add("CallExpression", ruleContextCheck(depsexposure.BackendSecurityMasteryCheckCall))
	table.addFrom("CallExpression", &exposureprototype.TrustBoundaryNamespace, &exposureprototype.StorageAclLibrariesNamespace)
	table.addFrom("NewExpression",
		&exposurecors.ErrorResponsesNamespace,
		&exposureprototype.MassAssignmentNamespace,
		&exposureprototype.TemplateAutoescapeNamespace,
		&exposureprototype.ValidationPipeNamespace,
		&exposurecors.GraphqlNamespace,
	)
	table.add("NewExpression", CheckResponseConstruction)
	table.addFrom("NewExpression", &exposureprototype.StorageAclLibrariesNamespace)
	table.add("NewExpression", CheckNew)
	table.addFrom("PropertyAccessExpression", &exposureprototype.UrlSecretsNamespace)
	table.add("PropertyAccessExpression", ruleContextCheck(depsexposure.CheckEnvRead))
	table.addFrom("ElementAccessExpression", &exposureprototype.UrlSecretsNamespace)
	table.add("ElementAccessExpression", ruleContextCheck(depsexposure.CheckEnvRead))
	table.add("ImportSpecifier", ruleContextCheck(depsexposure.CheckImportSpecifier))
	table.add("ReturnStatement", FrameworkErrorResponsesCheckReturn, ReflectedXssFrameworksCheckReturn)
	table.addFrom("ShorthandPropertyAssignment", &exposurecors.GraphqlErrorOptionsNamespace)
	table.add("ShorthandPropertyAssignment", ruleContextCheck(depsexposure.CheckConfigProperty))
	table.add("ArrowFunction", CheckArrowBody)
	table.addFrom("JsxAttribute", &exposurecors.FrontendSecurityNamespace, &scopedrizzle.JsxUrlNamespace)
	table.addFrom("MethodDeclaration", &exposurecors.GraphqlErrorOptionsNamespace)
	table.addFrom("PropertyAssignment",
		&exposurecors.CorsNamespace,
		&exposurecors.GraphqlNamespace,
		&exposurecors.GraphqlErrorOptionsNamespace,
		&exposureprototype.StorageAclNamespace,
		&exposurecors.FrontendSecurityNamespace,
		&exposureprototype.NextImageConfigNamespace,
	)
	table.add("PropertyAssignment", ruleContextCheck(depsexposure.CheckConfigProperty))
	return table.module()
}

// The checks of the files this unit owns run through the entries below; the other checks of the table are registered by
// the units that own their files.
func init() {
	const (
		corsRule         = "cors-credentials-any-origin"
		corsOriginRule   = "cors-origin-regex-unanchored"
		stackRule        = "error-stack-in-response"
		databaseRule     = "database-error-in-response"
		reflectedXssRule = "reflected-xss-response"
	)
	registerCheck(sec.HookCall, "exposure/cors-frameworks#checkCall", CorsFrameworksCheckCall, corsRule, corsOriginRule)
	registerCheck(sec.HookCall, "exposure/framework-error-responses#checkCall", FrameworkErrorResponsesCheckCall, stackRule, databaseRule)
	registerCheck(sec.HookCall, "exposure/reflected-xss-frameworks#checkCall", ReflectedXssFrameworksCheckCall, reflectedXssRule)
	registerCheck(sec.HookNew, "exposure/cors-frameworks#checkResponseConstruction", CheckResponseConstruction, corsRule)
	registerCheck(sec.HookNew, "exposure/reflected-xss-frameworks#checkNew", CheckNew, reflectedXssRule)
	registerCheck(sec.HookReturn, "exposure/framework-error-responses#checkReturn", FrameworkErrorResponsesCheckReturn, stackRule, databaseRule)
	registerCheck(sec.HookReturn, "exposure/reflected-xss-frameworks#checkReturn", ReflectedXssFrameworksCheckReturn, reflectedXssRule)
	registerCheck(sec.HookArrowFunction, "exposure/framework-error-responses#checkArrowBody", CheckArrowBody, stackRule, databaseRule)
}
