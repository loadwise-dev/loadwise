// Port of lib/security/scope/query-policy.ts.
//
// `prisma-scope-unverified`: a Prisma delegate call on a model that the performance policy
// protects must prove its scope with the configured field and trusted authorization function. Needs
// resolved Prisma client types.
package scopemongoose

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var prismaScopes = rule.NewKey[scopeTable]("scopemongoose.prisma-scopes")

var reads = jskit.SetOf(
	"findMany", "findUnique", "findUniqueOrThrow", "findFirst", "findFirstOrThrow", "count", "aggregate", "groupBy", "delete", "deleteMany",
)
var updates = jskit.SetOf("update", "updateMany", "updateManyAndReturn")
var creates = jskit.SetOf("create", "createMany", "createManyAndReturn")
var known = jskit.UnionOf(reads, updates, creates, jskit.SetOf("upsert", "findRaw", "aggregateRaw"))

func scopedWhere(expression *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) bool {
	condition := fields(expression)
	if condition == nil {
		return false
	}
	if direct, found := condition.Get(scope.Field); found {
		equality := fields(direct)
		var equals *ast.Node
		if equality != nil && equality.Len() == 1 {
			equals, _ = equality.Get("equals")
		}
		if trustedValue(direct, scope, typeChecker) || (equals != nil && trustedValue(equals, scope, typeChecker)) {
			return true
		}
	}
	// Any verified conjunct narrows every result. Every alternative of a disjunction must narrow it.
	conjunctionExpression, _ := condition.Get("AND")
	conjunction := plain(conjunctionExpression)
	if conjunction != nil {
		if ast.IsArrayLiteralExpression(conjunction) {
			if someOf(conjunction.Elements(), func(element *ast.Node) bool { return scopedWhere(element, scope, typeChecker) }) {
				return true
			}
		} else if scopedWhere(conjunction, scope, typeChecker) {
			return true
		}
	}
	alternativesExpression, _ := condition.Get("OR")
	alternatives := plain(alternativesExpression)
	return alternatives != nil &&
		ast.IsArrayLiteralExpression(alternatives) &&
		len(alternatives.Elements()) > 0 &&
		everyOf(alternatives.Elements(), func(element *ast.Node) bool { return scopedWhere(element, scope, typeChecker) })
}

func booleanSelection(typ *checker.Type) bool {
	if typ == nil {
		return false
	}
	if typ.IsUnion() {
		return everyOf(typ.Types(), booleanSelection)
	}
	return typ.Flags()&(checker.TypeFlagsBooleanLike|checker.TypeFlagsUndefined) != 0
}

func scalarProjection(options *jskit.Map[string, *ast.Node], scope *scopePolicy, typeChecker *checker.Checker) bool {
	if options.Has("include") {
		return false
	}
	selected, _ := options.Get("select")
	if selected == nil {
		return true
	}
	selection := fields(selected)
	return selection != nil &&
		everyOf(selection.Keys(), func(key string) bool {
			value, _ := selection.Get(key)
			return value.Kind == ast.KindFalseKeyword ||
				(value.Kind == ast.KindTrueKeyword &&
					(key == scope.Field || booleanSelection(typeChecker.GetContextualType(value, checker.ContextFlagsNone))))
		})
}

func hasUnverifiedRelationCall(call *ast.Node) bool {
	result := call
	for ast.IsParenthesizedExpression(tsx.Parent(result)) {
		result = tsx.Parent(result)
	}
	chained := tsx.Parent(result)
	if (ast.IsPropertyAccessExpression(chained) || ast.IsElementAccessExpression(chained)) &&
		expressionOf(chained) == result &&
		ast.IsCallExpression(tsx.Parent(chained)) &&
		expressionOf(tsx.Parent(chained)) == chained {
		name := ""
		hasName := false
		if ast.IsPropertyAccessExpression(chained) {
			name, hasName = chained.Name().Text(), true
		} else if argument := chained.AsElementAccessExpression().ArgumentExpression; ast.IsStringLiteralLike(argument) {
			name, hasName = argument.Text(), true
		}
		return !hasName || (name != "then" && name != "catch" && name != "finally")
	}
	return false
}

// scopedValue is the scoped write data; absent data is never scoped.
func scopedValue(expression *ast.Node, scope *scopePolicy, typeChecker *checker.Checker, creating bool) bool {
	return expression != nil && scopedData(expression, scope, typeChecker, creating)
}

func missingEvidence(call *ast.Node, operation string, scope *scopePolicy, context *model.SecurityRuleContext) string {
	if !context.StrictNullChecks() {
		return "Enable strictNullChecks to verify the scope value."
	}
	if hasUnverifiedRelationCall(call) {
		return "A chained relation lookup needs a separate scope review."
	}
	arguments := tsx.Arguments(call)
	var options *jskit.Map[string, *ast.Node]
	if len(arguments) > 0 {
		options = fields(arguments[0])
	}
	if len(arguments) != 1 || options == nil {
		return "Use explicit query options so the scope can be checked."
	}
	typeChecker := context.Checker
	if !scalarProjection(options, scope, typeChecker) {
		return "The projection may return related records. Verify their scope separately."
	}
	if !(reads[operation] || updates[operation] || creates[operation] || operation == "upsert") {
		return "This delegate operation needs a separate scope review."
	}
	where, _ := options.Get("where")
	if !creates[operation] && !scopedWhere(where, scope, typeChecker) {
		return "Constrain where." + scope.Field + " to the scalar returned by the configured authorization function."
	}
	if creates[operation] {
		dataExpression, _ := options.Get("data")
		data := plain(dataExpression)
		rows := []*ast.Node{data}
		if data != nil && operation != "create" && ast.IsArrayLiteralExpression(data) {
			rows = data.Elements()
		}
		if len(rows) == 0 || !everyOf(rows, func(row *ast.Node) bool { return scopedValue(row, scope, typeChecker, true) }) {
			return "Each created row needs a proven scope and verifiable scalar write data."
		}
	}
	if updates[operation] {
		data, _ := options.Get("data")
		if !scopedValue(data, scope, typeChecker, false) {
			return "Verify the update preserves the authorized scope, including any nested relation writes."
		}
	}
	if operation == "upsert" {
		create, _ := options.Get("create")
		update, _ := options.Get("update")
		if !(scopedValue(create, scope, typeChecker, true) && scopedValue(update, scope, typeChecker, false)) {
			return "Verify the scope of both the create and update branches."
		}
	}
	return ""
}

// capitalizeFirst is `spelling[0].toUpperCase() + spelling.slice(1)`.
func capitalizeFirst(spelling string) string {
	return jskit.ToUpperCase(jskit.CharAt(spelling, 0)) + jskit.SliceFrom(spelling, 1)
}

func checkQueryPolicy(call *ast.Node, context *model.SecurityRuleContext) {
	scopes := scopeTableOf(context.Scan, prismaScopes, "prismaScopes")
	if scopes == nil {
		return
	}
	access := expressionOf(call)
	dot := ast.IsPropertyAccessExpression(access)
	if !dot && !ast.IsElementAccessExpression(access) {
		return
	}
	var key *ast.Node
	operation := ""
	if dot {
		key = access.Name()
		operation = access.Name().Text()
	} else {
		key = access.AsElementAccessExpression().ArgumentExpression
		if ast.IsStringLiteralLike(key) {
			operation = key.Text()
		}
	}
	receiver := expressionOf(access)
	spelling := ""
	if ast.IsPropertyAccessExpression(receiver) {
		spelling = receiver.Name().Text()
	} else if ast.IsIdentifier(receiver) {
		spelling = receiver.Text()
	}
	configuredName := spelling != "" && (scopes.hasOwn(spelling) || scopes.hasOwn(capitalizeFirst(spelling)))
	dynamicKey := !dot && !ast.IsStringLiteralLike(key)
	if !known[operation] && !configuredName && !dynamicKey {
		return
	}
	modelName := ""
	if operation != "" {
		if name, found := ormprisma.PrismaModelName(context.FS(), key, context.Checker); found {
			modelName = name
		}
	}
	verifiedModel := modelName
	if verifiedModel == "" && (configuredName || dynamicKey) {
		if name, found := ormprisma.PrismaModelNameFromReceiver(receiver, context.Checker); found {
			verifiedModel = name
		}
	}
	if verifiedModel == "" || !scopes.hasOwn(verifiedModel) {
		return
	}
	var detail string
	if modelName != "" || (!dot && known[operation]) {
		detail = missingEvidence(call, operation, scopes[verifiedModel], context)
	} else {
		detail = "This delegate operation needs a separate scope review."
	}
	if detail != "" {
		context.Report(
			key,
			"prisma-scope-unverified",
			verifiedModel+" scope policy: "+detail,
			"",
			scopeFixEvidence(call, scopes[verifiedModel], context.Checker),
		)
	}
}

// QueryPolicyNamespace is the `import * as` namespace of query-policy.ts (its `checks` export). The brief names it Namespace for all four
// policy files; one package cannot hold four, so the file prefix is added.
var QueryPolicyNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(checkQueryPolicy)}
