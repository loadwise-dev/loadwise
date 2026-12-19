// Port of lib/security/scope/mongodb-policy.ts.
//
// `mongodb-scope-unverified`: a MongoDB driver call on a collection that `mongodbScopes` protects
// must pin the configured field to the trusted authorization helper. The collection is named by a
// literal `db.collection('invoices')`, directly or through a const. Needs resolved mongodb types.
package scopedrizzle

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const mongodbPolicyRuleId = "mongodb-scope-unverified"

var mongodbPackages = []string{"mongodb"}

var mongodbScopes = rule.NewKey[*scopeTable]("scopedrizzle.mongodb-scopes")

// collectionName returns "" for undefined (a collection name is never empty).
func collectionName(receiver *ast.Node, typeChecker *checker.Checker, context *model.SecurityRuleContext) string {
	node := plain(receiver)
	if ast.IsIdentifier(node) {
		declaration := secmisc.ResolvedDeclaration(node, typeChecker)
		if declaration == nil ||
			!ast.IsVariableDeclaration(declaration) ||
			!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) ||
			declaration.Initializer() == nil {
			return ""
		}
		node = plain(declaration.Initializer())
	}
	if ast.IsCallExpression(node) &&
		ast.IsPropertyAccessExpression(expressionOf(node)) &&
		expressionOf(node).Name().Text() == "collection" &&
		perfanalysis.DeclaredInPackage(context.FS(), expressionOf(node).Name(), typeChecker, mongodbPackages) {
		name, _ := stringValue(argumentAt(tsx.Arguments(node), 0))
		return name
	}
	return ""
}

func mongodbPolicyCheck(call *ast.Node, context *model.SecurityRuleContext) {
	scopes := scopeTableOf(context.Scan, mongodbScopes, "mongodbScopes")
	operation := methodName(call)
	receiver := secmisc.ReceiverOf(call)
	if scopes == nil || operation == "" || receiver == nil || ast.IsOptionalChain(call) || !secmisc.MongoOperations[operation] {
		return
	}
	access := expressionOf(call)
	site := access
	if ast.IsPropertyAccessExpression(access) {
		site = access.Name()
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), site, context.Checker, mongodbPackages) {
		return
	}
	collection := collectionName(receiver, context.Checker, context)
	if collection == "" || !scopes.hasOwn(collection) {
		return
	}
	if !context.StrictNullChecks() {
		context.Report(site, mongodbPolicyRuleId, secmisc.ScopeMessage(collection, "Enable strictNullChecks to verify the scope value."), "", nil)
		return
	}
	evidence := secmisc.MongoEvidence(operation, tsx.Arguments(call), scopes.get(collection).policy, context.Checker, false)
	if evidence != nil {
		context.Report(site, mongodbPolicyRuleId, secmisc.ScopeMessage(collection, evidence.Detail), evidence.ContextualReason, nil)
	}
}

// MongodbPolicyNamespace is the `import * as` namespace of mongodb-policy.ts. The brief names it Namespace for eight files; one
// package cannot hold eight, so the file prefix is added.
var MongodbPolicyNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(mongodbPolicyCheck)}
