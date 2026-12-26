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

// checkedNodes is the kind of node a check reads: the engine hook for it and the key of the module's `checks` table.
type checkedNodes struct {
	hook rule.Hook
	kind string
}

var (
	callNodes               = checkedNodes{sec.HookCall, "CallExpression"}
	newNodes                = checkedNodes{sec.HookNew, "NewExpression"}
	propertyAssignmentNodes = checkedNodes{sec.HookPropertyAssignment, "PropertyAssignment"}
	binaryNodes             = checkedNodes{sec.HookBinary, "BinaryExpression"}
	propertyAccessNodes     = checkedNodes{sec.HookPropertyAccess, "PropertyAccessExpression"}
	elementAccessNodes      = checkedNodes{sec.HookElementAccess, "ElementAccessExpression"}
)

// register links one check under a `module#function` name that order.go lists. It also records the check in the
// module's `checks` table, which the index of the exposure rules reads.
func register(namespace *model.SecurityCheckModule, nodes checkedNodes, name string, check model.SecurityCheck, rules ...string) {
	if namespace.Checks == nil {
		namespace.Checks = jskit.NewMap[string, []model.SecurityCheck]()
	}
	namespace.Checks.Set(nodes.kind, []model.SecurityCheck{check})
	rule.Register(rule.Entry{
		Unit: unitID, Hook: nodes.hook, Name: "exposure/" + name, Rules: rules,
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, securityContextOf(context))
		},
	})
}

func init() {
	register(&MassAssignmentNamespace, callNodes, "mass-assignment#checkCall", massAssignmentCheckCall, massAssignmentRuleId)
	register(&PrototypePollutionNamespace, callNodes, "prototype-pollution#checkCall", prototypePollutionCheckCall, prototypePollutionRuleId)
	register(&ReflectedXssNamespace, callNodes, "reflected-xss#checkCall", reflectedXssCheckCall, reflectedXssRuleId)
	register(&TemplateAutoescapeNamespace, callNodes, "template-autoescape#check", templateAutoescapeCheck, templateAutoescapeRuleId)
	register(&XmlNamespace, callNodes, "xml#check", xmlCheck, xmlRuleId)
	register(&PasswordResponseNamespace, callNodes, "password-response#checkCall", passwordResponseCheckCall, passwordResponseRuleId)
	register(&UrlSecretsNamespace, callNodes, "url-secrets#checkCall", urlSecretsCheckCall, urlSecretsRuleId)
	register(&WebhookVerificationNamespace, callNodes, "webhook-verification#check", webhookVerificationCheck, webhookRuleId)
	register(&TrustBoundaryNamespace, callNodes, "trust-boundary#checkCall", trustBoundaryCheckCall, trustBoundaryRuleId)
	register(&StorageAclLibrariesNamespace, callNodes, "storage-acl-libraries#check", storageAclLibrariesCheck, storageAclLibrariesRuleId)

	register(&MassAssignmentNamespace, newNodes, "mass-assignment#checkNew", massAssignmentCheckNew, massAssignmentRuleId)
	register(&TemplateAutoescapeNamespace, newNodes, "template-autoescape#check", templateAutoescapeCheck, templateAutoescapeRuleId)
	register(&ValidationPipeNamespace, newNodes, "validation-pipe#check", validationPipeCheck, validationPipeRuleId)
	register(&StorageAclLibrariesNamespace, newNodes, "storage-acl-libraries#check", storageAclLibrariesCheck, storageAclLibrariesRuleId)

	register(&StorageAclNamespace, propertyAssignmentNodes, "storage-acl#checkProperty", storageAclCheckProperty, storageAclRuleId)
	register(&NextImageConfigNamespace, propertyAssignmentNodes, "next-image-config#checkProperty", nextImageCheckProperty, nextImageRuleId)

	register(&PrototypePollutionNamespace, binaryNodes, "prototype-pollution#checkAssignment", prototypePollutionCheckAssignment, prototypePollutionRuleId)
	register(&ReflectedXssNamespace, binaryNodes, "reflected-xss#checkAssignment", reflectedXssCheckAssignment, reflectedXssRuleId)
	register(&TemplateAutoescapeNamespace, binaryNodes, "template-autoescape#checkAssignment", templateAutoescapeCheckAssignment, templateAutoescapeRuleId)
	register(&TrustBoundaryNamespace, binaryNodes, "trust-boundary#checkAssignment", trustBoundaryCheckAssignment, trustBoundaryRuleId)

	register(&UrlSecretsNamespace, propertyAccessNodes, "url-secrets#checkFieldAccess", urlSecretsCheckFieldAccess, urlSecretsRuleId)
	register(&UrlSecretsNamespace, elementAccessNodes, "url-secrets#checkFieldAccess", urlSecretsCheckFieldAccess, urlSecretsRuleId)
}
