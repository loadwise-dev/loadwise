package exposureprototype

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const unitID = "R-sec-exposure-prototype"

func unwrap(node *ast.Node) *ast.Node { return sharedmisc.UnwrapExpression(tsx.Unreparse(node)) }

func nodeText(node *ast.Node) string { return tsx.Text(ast.GetSourceFileOfNode(node), node) }

// unreparsedArguments is call.arguments with the casts typescript-go synthesizes from JSDoc looked through.
func unreparsedArguments(call *ast.Node) []*ast.Node {
	arguments := tsx.Arguments(call)
	result := make([]*ast.Node, len(arguments))
	for index, argument := range arguments {
		result[index] = tsx.Unreparse(argument)
	}
	return result
}

// argumentAt is call.arguments[index]; nil where the TS has undefined.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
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

type packageTypeTest = func(node *ast.Node, packages []string, typeNames []string) bool

// packageTypeTests holds the per-file isPackageType of the security rule context (createPackageTypeChecker).
var packageTypeTests = rule.NewKey[packageTypeTest](unitID + ".isPackageType")

// isPackageType is context.isPackageType of the security rule context.
// TODO(H-model): SecurityRuleContext has no IsPackageType member, so the test is created here, once per file.
func isPackageType(context *model.SecurityRuleContext, node *ast.Node, packages []string, typeNames []string) bool {
	test := packageTypeTests.InFile(context.Context, func() packageTypeTest {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return test(node, packages, typeNames)
}

var securityContexts = rule.NewKey[*model.SecurityRuleContext](unitID + ".context")
var programTaints = rule.NewKey[model.TaintApi](unitID + ".taint")

// lazyTaint is `get taint()` of the security rule context: createTaint(program) on first use.
type lazyTaint struct {
	context *rule.Context
}

func (lazy lazyTaint) api() model.TaintApi {
	return programTaints.InProgram(lazy.context.Program, func() model.TaintApi {
		return *taintcall.CreateTaint(lazy.context.Program.TS)
	})
}

func (lazy lazyTaint) Trace(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace {
	return lazy.api().Trace(expression, sinkKind, parameterModel)
}

func (lazy lazyTaint) IsUntracedParameter(expression *ast.Node) bool {
	return lazy.api().IsUntracedParameter(expression)
}

func (lazy lazyTaint) UrlControl(expression *ast.Node) *model.UrlControl {
	return lazy.api().UrlControl(expression)
}

// securityContextOf is the SecurityRuleContext of the file `context` runs on.
// FileContext is not set: no rule of this unit reads it, and building it here would run foundation code that is not
// ported yet.
// TODO(F-scan-program): drop this once the security analyzer passes a SecurityRuleContext (fileContext, libraryCall,
// taint). With `security.models` declared the taint must be ObserveTaint(createTaint(program)).
func securityContextOf(context *rule.Context) *model.SecurityRuleContext {
	if shared, linked := sec.SecurityContext(context); linked {
		return shared
	}
	return securityContexts.InFile(context, func() *model.SecurityRuleContext {
		libraryCalls := map[*ast.Node]*model.LibraryCall{}
		return &model.SecurityRuleContext{
			Context: context,
			Taint:   lazyTaint{context: context},
			LibraryCall: func(call *ast.Node) *model.LibraryCall {
				found, known := libraryCalls[call]
				if !known {
					found = securitybindings.LibraryCall(call, context)
					libraryCalls[call] = found
				}
				return found
			},
		}
	})
}

// register links one check under the name lib/security/analyze.ts gives it: the module path below lib/security, `#`,
// and the function the module index registers. It also records the check in the module's `checks` table, which the
// index of the exposure rules reads.
func register(namespace *model.SecurityCheckModule, hook rule.Hook, kind string, name string, check model.SecurityCheck, rules ...string) {
	if namespace.Checks == nil {
		namespace.Checks = jskit.NewMap[string, []model.SecurityCheck]()
	}
	namespace.Checks.Set(kind, []model.SecurityCheck{check})
	rule.Register(rule.Entry{
		Unit: unitID, Hook: hook, Name: "exposure/" + name, Rules: rules,
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, securityContextOf(context))
		},
	})
}

func init() {
	register(&MassAssignmentNamespace, sec.HookCall, "CallExpression", "mass-assignment#checkCall", massAssignmentCheckCall, massAssignmentRuleId)
	register(&PrototypePollutionNamespace, sec.HookCall, "CallExpression", "prototype-pollution#checkCall", prototypePollutionCheckCall, prototypePollutionRuleId)
	register(&ReflectedXssNamespace, sec.HookCall, "CallExpression", "reflected-xss#checkCall", reflectedXssCheckCall, reflectedXssRuleId)
	register(&TemplateAutoescapeNamespace, sec.HookCall, "CallExpression", "template-autoescape#check", templateAutoescapeCheck, templateAutoescapeRuleId)
	register(&XmlNamespace, sec.HookCall, "CallExpression", "xml#check", xmlCheck, xmlRuleId)
	register(&PasswordResponseNamespace, sec.HookCall, "CallExpression", "password-response#checkCall", passwordResponseCheckCall, passwordResponseRuleId)
	register(&UrlSecretsNamespace, sec.HookCall, "CallExpression", "url-secrets#checkCall", urlSecretsCheckCall, urlSecretsRuleId)
	register(&WebhookVerificationNamespace, sec.HookCall, "CallExpression", "webhook-verification#check", webhookVerificationCheck, webhookRuleId)
	register(&TrustBoundaryNamespace, sec.HookCall, "CallExpression", "trust-boundary#checkCall", trustBoundaryCheckCall, trustBoundaryRuleId)
	register(&StorageAclLibrariesNamespace, sec.HookCall, "CallExpression", "storage-acl-libraries#check", storageAclLibrariesCheck, storageAclLibrariesRuleId)

	register(&MassAssignmentNamespace, sec.HookNew, "NewExpression", "mass-assignment#checkNew", massAssignmentCheckNew, massAssignmentRuleId)
	register(&TemplateAutoescapeNamespace, sec.HookNew, "NewExpression", "template-autoescape#check", templateAutoescapeCheck, templateAutoescapeRuleId)
	register(&ValidationPipeNamespace, sec.HookNew, "NewExpression", "validation-pipe#check", validationPipeCheck, validationPipeRuleId)
	register(&StorageAclLibrariesNamespace, sec.HookNew, "NewExpression", "storage-acl-libraries#check", storageAclLibrariesCheck, storageAclLibrariesRuleId)

	register(&StorageAclNamespace, sec.HookPropertyAssignment, "PropertyAssignment", "storage-acl#checkProperty", storageAclCheckProperty, storageAclRuleId)
	register(&NextImageConfigNamespace, sec.HookPropertyAssignment, "PropertyAssignment", "next-image-config#checkProperty", nextImageCheckProperty, nextImageRuleId)

	register(&PrototypePollutionNamespace, sec.HookBinary, "BinaryExpression", "prototype-pollution#checkAssignment", prototypePollutionCheckAssignment, prototypePollutionRuleId)
	register(&ReflectedXssNamespace, sec.HookBinary, "BinaryExpression", "reflected-xss#checkAssignment", reflectedXssCheckAssignment, reflectedXssRuleId)
	register(&TemplateAutoescapeNamespace, sec.HookBinary, "BinaryExpression", "template-autoescape#checkAssignment", templateAutoescapeCheckAssignment, templateAutoescapeRuleId)
	register(&TrustBoundaryNamespace, sec.HookBinary, "BinaryExpression", "trust-boundary#checkAssignment", trustBoundaryCheckAssignment, trustBoundaryRuleId)

	register(&UrlSecretsNamespace, sec.HookPropertyAccess, "PropertyAccessExpression", "url-secrets#checkFieldAccess", urlSecretsCheckFieldAccess, urlSecretsRuleId)
	register(&UrlSecretsNamespace, sec.HookElementAccess, "ElementAccessExpression", "url-secrets#checkFieldAccess", urlSecretsCheckFieldAccess, urlSecretsRuleId)
}
