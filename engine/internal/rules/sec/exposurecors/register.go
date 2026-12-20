package exposurecors

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func unwrap(node *ast.Node) *ast.Node { return sharedmisc.UnwrapExpression(tsx.Unreparse(node)) }

func nodeText(node *ast.Node) string { return tsx.Text(ast.GetSourceFileOfNode(node), node) }

func argument(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

const unitID = "R-sec-exposure-cors"

var securityContext = rule.NewKey[*model.SecurityRuleContext](unitID + ".context")

func init() {
	kinds := map[rule.Hook]string{
		sec.HookBinary: "BinaryExpression", sec.HookCall: "CallExpression", sec.HookNew: "NewExpression",
		sec.HookShorthandPropertyAssignment: "ShorthandPropertyAssignment", sec.HookJsxAttribute: "JsxAttribute",
		sec.HookMethodDeclaration: "MethodDeclaration", sec.HookPropertyAssignment: "PropertyAssignment",
	}
	register := func(namespace *model.SecurityCheckModule, hook rule.Hook, name string, check model.SecurityCheck, rules ...string) {
		if namespace.Checks == nil {
			namespace.Checks = jskit.NewMap[string, []model.SecurityCheck]()
		}
		namespace.Checks.Set(kinds[hook], []model.SecurityCheck{check})
		rule.Register(rule.Entry{Unit: unitID, Hook: hook, Name: "exposure/" + name, Rules: rules,
			Node: func(context *rule.Context, node *ast.Node) {
				if shared, linked := sec.SecurityContext(context); linked {
					check(node, shared)
					return
				}
				current := securityContext.InFile(context, func() *model.SecurityRuleContext {
					fileContext := seccore.CreateFileContext(context)
					libraryCalls := map[*ast.Node]*model.LibraryCall{}
					return &model.SecurityRuleContext{Context: context, FileContext: &model.FileContext{
						IsTestSource: fileContext.IsTestSource(), TestSourceReason: fileContext.TestSourceReason(),
						UnderNonProductionGuard: fileContext.UnderNonProductionGuard,
					}, LibraryCall: func(call *ast.Node) *model.LibraryCall {
						found, known := libraryCalls[call]
						if !known {
							found = securitybindings.LibraryCall(call, context)
							libraryCalls[call] = found
						}
						return found
					}}
				})
				check(node, current)
			},
		})
	}
	const domRule = "dom-xss-sink"
	const postMessageRule = "postmessage-missing-origin-check"
	register(&ErrorResponsesNamespace, sec.HookBinary, "error-responses#checkAssignment", checkAssignment, errorResponsesRuleId, databaseRuleId)
	register(&FrontendSecurityNamespace, sec.HookBinary, "frontend-security#checkAssignment", frontendSecurityCheckAssignment, domRule, postMessageRule)
	register(&CorsNamespace, sec.HookCall, "cors#checkCall", checkCall, RuleId, corsOriginRegexRuleId)
	register(&ErrorResponsesNamespace, sec.HookCall, "error-responses#checkCall", errorResponsesCheckCall, errorResponsesRuleId, databaseRuleId)
	register(&GraphqlNamespace, sec.HookCall, "graphql#checkCall", graphqlCheckCall, depthLimitRuleId)
	register(&FrontendSecurityNamespace, sec.HookCall, "frontend-security#checkCall", frontendSecurityCheckCall, domRule, "angular-bypass-security-trust", "frontend-storage-secret-token", postMessageRule)
	register(&ErrorResponsesNamespace, sec.HookNew, "error-responses#checkNew", checkNew, errorResponsesRuleId, databaseRuleId)
	register(&GraphqlNamespace, sec.HookNew, "graphql#checkServer", checkServer, depthLimitRuleId)
	register(&GraphqlErrorOptionsNamespace, sec.HookShorthandPropertyAssignment, "graphql-error-options#checkShorthand", checkShorthand, graphqlErrorOptionsStackRuleId)
	register(&FrontendSecurityNamespace, sec.HookJsxAttribute, "frontend-security#checkJsxAttribute", checkJsxAttribute, domRule, "react-dangerously-set-inner-html")
	register(&GraphqlErrorOptionsNamespace, sec.HookMethodDeclaration, "graphql-error-options#checkMethod", checkMethod, graphqlErrorOptionsStackRuleId)
	register(&CorsNamespace, sec.HookPropertyAssignment, "cors#checkCorsProperty", checkCorsProperty, RuleId, corsOriginRegexRuleId)
	register(&GraphqlNamespace, sec.HookPropertyAssignment, "graphql#checkProperty", graphqlCheckProperty, graphqlRuleId)
	register(&GraphqlErrorOptionsNamespace, sec.HookPropertyAssignment, "graphql-error-options#checkProperty", graphqlErrorOptionsCheckProperty, graphqlErrorOptionsStackRuleId, graphqlErrorOptionsDatabaseRuleId)
	register(&FrontendSecurityNamespace, sec.HookPropertyAssignment, "frontend-security#checkProperty", frontendSecurityCheckProperty, "vue-v-html-unsanitized")
}
