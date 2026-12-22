// Port of lib/security/scope/typeorm-policy.ts.
//
// `typeorm-scope-unverified`: a Repository, EntityManager or select QueryBuilder call on an entity
// that `typeormScopes` protects must pin the configured property to the trusted authorization
// helper. Needs resolved typeorm types.
package scopemongoose

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const typeormPolicyRuleId = "typeorm-scope-unverified"

var typeormScopes = rule.NewKey[scopeTable]("scopemongoose.typeorm-scopes")

// Where each operation keeps its filter: `options` holds `{ where }`, `where` is the filter itself.
var optionReads = jskit.SetOf("find", "findOne", "findOneOrFail", "findAndCount", "count", "exists")
var whereReads = jskit.SetOf("findBy", "findOneBy", "findOneByOrFail", "findAndCountBy", "countBy", "existsBy")
var aggregates = jskit.SetOf("sum", "average", "minimum", "maximum")
var criteriaWrites = jskit.SetOf("delete", "softDelete", "restore", "increment", "decrement")
var unfilteredWrites = jskit.SetOf("updateAll", "deleteAll", "clear")
var executors = jskit.SetOf(
	"getMany", "getOne", "getOneOrFail", "getManyAndCount", "getCount", "getExists", "getRawMany", "getRawOne", "getRawAndEntities", "stream",
)

// QueryBuilder steps that neither widen the WHERE nor read another table.
var neutralSteps = jskit.SetOf(
	"select", "addSelect", "andWhere", "setParameter", "setParameters", "orderBy", "addOrderBy", "skip", "take", "limit", "offset",
	"groupBy", "addGroupBy", "cache", "withDeleted",
)

func inTypeorm(declaration *ast.Node) bool {
	segments := strings.Split(system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName()), "/node_modules/")
	return len(segments) > 1 && relcore.IsTypeormPackage(system.PackageNameOf(segments[len(segments)-1]))
}

// typeormOwner is the TypeORM class that declares a method, such as `Repository` for `repo.find`.
func typeormOwner(symbol *ast.Symbol) string {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return ""
	}
	declaration := symbol.Declarations[0]
	owner := declaration.Parent
	if owner == nil || !(ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner)) || owner.Name() == nil {
		return ""
	}
	if inTypeorm(declaration) {
		return owner.Name().Text()
	}
	return ""
}

// repositoryEntity is `Invoice` for a `Repository<Invoice>` or a class extending it; "" is undefined.
func repositoryEntity(typ *checker.Type, typeChecker *checker.Checker, depth int) string {
	symbol := typ.Symbol()
	if symbol == nil || depth > 3 {
		return ""
	}
	declarations := symbol.Declarations
	if symbol.Name == "Repository" && len(declarations) > 0 && everyOf(declarations, inTypeorm) {
		// TypeScript throws on a type that is not a reference; typescript-go panics. The guard keeps the file analysed (unreachable for a Repository type).
		if typ.ObjectFlags()&checker.ObjectFlagsReference == 0 {
			return ""
		}
		typeArguments := typeChecker.GetTypeArguments(typ)
		if len(typeArguments) == 0 {
			return ""
		}
		if entity := typeArguments[0].Symbol(); entity != nil {
			return entity.Name
		}
		return ""
	}
	if !someOf(declarations, ast.IsClassDeclaration) {
		return ""
	}
	for _, base := range typeChecker.GetBaseTypes(typ) {
		if entity := repositoryEntity(base, typeChecker, depth+1); entity != "" {
			return entity
		}
	}
	return ""
}

// relatedRows: shapes TypeORM answers with related rows, which carry their own scope.
func relatedRows(options *jskit.Map[string, *ast.Node]) bool {
	return options.Has("relations") || options.Has("join")
}

func typeormPolicyScopedWhere(where *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) bool {
	node := plain(where)
	syntax := secmisc.PlainSyntax(scope.Field, nil)
	// An array of where objects is an OR: every alternative must keep the scope.
	if node != nil && ast.IsArrayLiteralExpression(node) {
		return len(node.Elements()) > 0 &&
			everyOf(node.Elements(), func(element *ast.Node) bool { return secmisc.ScopedFilter(element, scope.policy, typeChecker, syntax) })
	}
	return secmisc.ScopedFilter(where, scope.policy, typeChecker, syntax)
}

func constrainWhere(scope *scopePolicy) string {
	return "Constrain where." + scope.Field + " to the scalar returned by the configured authorization function."
}

// optionsEvidence is `find({ where, relations })` and the other calls that take find options.
func optionsEvidence(options *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) string {
	entries := secmisc.ObjectEntries(options, typeChecker, nil)
	if entries == nil {
		return "Use explicit find options so the scope can be checked."
	}
	if relatedRows(entries) {
		return "The query loads relations. Verify their scope separately."
	}
	where, _ := entries.Get("where")
	if !typeormPolicyScopedWhere(where, scope, typeChecker) {
		return constrainWhere(scope)
	}
	return ""
}

func writeEvidence(operation string, args []*ast.Node, scope *scopePolicy, typeChecker *checker.Checker) string {
	if operation == "insert" {
		data := plain(argumentAt(args, 0))
		rows := []*ast.Node{data}
		if data != nil && ast.IsArrayLiteralExpression(data) {
			rows = data.Elements()
		}
		if len(rows) == 0 || !everyOf(rows, func(row *ast.Node) bool { return secmisc.ScopedDocument(row, scope.policy, typeChecker, true) }) {
			return "Each inserted row needs the scoped property set by the configured authorization function."
		}
		return ""
	}
	if !typeormPolicyScopedWhere(argumentAt(args, 0), scope, typeChecker) {
		return constrainWhere(scope)
	}
	if !secmisc.ScopedDocument(argumentAt(args, 1), scope.policy, typeChecker, false) {
		return "Verify the update preserves the authorized scope with explicit assignments."
	}
	return ""
}

func typeormPolicyMissingEvidence(operation string, args []*ast.Node, scope *scopePolicy, context *model.SecurityRuleContext) string {
	typeChecker := context.Checker
	if !context.StrictNullChecks() {
		return "Enable strictNullChecks to verify the scope value."
	}
	if unfilteredWrites[operation] {
		return "This operation affects every row. Filter it by the scoped property."
	}
	if optionReads[operation] {
		return optionsEvidence(argumentAt(args, 0), scope, typeChecker)
	}
	if operation == "update" || operation == "insert" {
		return writeEvidence(operation, args, scope, typeChecker)
	}
	// `findBy(where)` and `delete(criteria)` take the filter first; `sum(column, where)` second.
	where := argumentAt(args, 0)
	if aggregates[operation] {
		where = argumentAt(args, 1)
	}
	if !typeormPolicyScopedWhere(where, scope, typeChecker) {
		return constrainWhere(scope)
	}
	return ""
}

var knownOperations = jskit.UnionOf(
	optionReads, whereReads, aggregates, criteriaWrites, unfilteredWrites, jskit.SetOf("update", "insert"),
)

// finalParameters: QueryBuilder shares parameter names across clauses. Each later binding wins, including
// assignments from another condition whose SQL does not mention the scope.
func finalParameters(steps []QueryStep, typeChecker *checker.Checker) map[string]*ast.Node {
	parameters := map[string]*ast.Node{}
	for _, step := range steps {
		arguments := tsx.Arguments(step.Call)
		first, second := argumentAt(arguments, 0), argumentAt(arguments, 1)
		if step.Name == "setParameter" {
			key, _ := stringValue(first)
			if key != "" && second != nil {
				parameters[key] = second
			} else {
				clear(parameters)
			}
			continue
		}
		if step.Name != "where" && step.Name != "andWhere" && step.Name != "setParameters" {
			continue
		}
		values := second
		if step.Name == "setParameters" {
			values = first
		}
		if values == nil {
			continue
		}
		entries := secmisc.ObjectEntries(values, typeChecker, nil)
		if entries == nil {
			clear(parameters)
		} else {
			for _, key := range entries.Keys() {
				value, _ := entries.Get(key)
				parameters[key] = value
			}
		}
	}
	return parameters
}

// parameterCondition is `alias.field = :name` with `{ name: requireOrg() }`: the one WHERE text this check can verify.
var parameterCondition = jsre.MustCompile(`^\s*(?:(\w+)\.)?(\w+)\s*=\s*:(\w+)\s*$`, "")

// verifiedCondition takes alias as nil for undefined.
func verifiedCondition(step *ast.Node, alias *string, scope *scopePolicy, typeChecker *checker.Checker, parameters map[string]*ast.Node) bool {
	conditionText, _ := stringValue(argumentAt(tsx.Arguments(step), 0))
	match := parameterCondition.Exec(conditionText)
	if match == nil {
		return false
	}
	column, _ := match.Group(2)
	if column != scope.Field {
		return false
	}
	if qualifier, qualified := match.Group(1); qualified && (alias == nil || qualifier != *alias) {
		return false
	}
	parameterName, _ := match.Group(3)
	parameter := parameters[parameterName]
	return parameter != nil && trustedValue(parameter, scope, typeChecker)
}

func checkQueryBuilder(root *ast.Node, alias *string, modelName string, scope *scopePolicy, context *model.SecurityRuleContext) {
	steps := secmisc.ChainedCalls(root, false)
	executed := findIndexOf(steps, func(step QueryStep) bool { return executors[step.Name] })
	if executed < 0 {
		return
	}
	site := expressionOf(steps[executed].Call)
	node := site
	if ast.IsPropertyAccessExpression(site) {
		node = site.Name()
	}
	if !context.StrictNullChecks() {
		context.Report(node, typeormPolicyRuleId, secmisc.ScopeMessage(modelName, "Enable strictNullChecks to verify the scope value."), "", nil)
		return
	}
	// A later where() replaces every earlier condition.
	lastWhere := findLastIndexOf(steps[:executed], func(step QueryStep) bool { return step.Name == "where" })
	effective := steps[max(lastWhere, 0):executed]
	parameters := finalParameters(steps[:executed], context.Checker)
	verified := someOf(effective, func(step QueryStep) bool {
		return (step.Name == "where" || step.Name == "andWhere") &&
			verifiedCondition(step.Call, alias, scope, context.Checker, parameters)
	})
	opaque := someOf(steps[:executed], func(step QueryStep) bool { return step.Name != "where" && !neutralSteps[step.Name] })
	if verified && !opaque {
		return
	}
	qualifier := ""
	if alias != nil && *alias != "" {
		qualifier = *alias + "."
	}
	reason := ""
	if opaque || lastWhere >= 0 {
		reason = "Review the QueryBuilder conditions, joins and parameters for the configured scope."
	}
	context.Report(
		node,
		typeormPolicyRuleId,
		secmisc.ScopeMessage(
			modelName,
			"Constrain the WHERE with "+qualifier+scope.Field+" = :parameter bound to the configured authorization function.",
		),
		reason,
		nil,
	)
}

func typeormPolicyCheck(call *ast.Node, context *model.SecurityRuleContext) {
	scopes := scopeTableOf(context.Scan, typeormScopes, "typeormScopes")
	operation := methodName(call)
	receiver := secmisc.ReceiverOf(call)
	if scopes == nil || operation == "" || receiver == nil || ast.IsOptionalChain(call) {
		return
	}
	if !knownOperations[operation] && operation != "createQueryBuilder" {
		return
	}
	access := expressionOf(call)
	name := access
	if ast.IsPropertyAccessExpression(access) {
		name = access.Name()
	}
	owner := typeormOwner(context.Checker.GetSymbolAtLocation(name))
	var modelName string
	args := tsx.Arguments(call)
	if owner == "Repository" {
		modelName = repositoryEntity(context.Checker.GetTypeAtLocation(receiver), context.Checker, 0)
	} else if owner == "EntityManager" || owner == "DataSource" {
		modelName, _ = secmisc.EntityName(argumentAt(args, 0), context.Checker)
		args = sliceFrom(args, 1)
	}
	if modelName == "" || !scopes.hasOwn(modelName) {
		return
	}
	scope := scopes[modelName]
	if operation == "createQueryBuilder" {
		// `manager.createQueryBuilder(Invoice, 'i')` names the alias after the entity.
		var alias *string
		if value, found := stringValue(argumentAt(args, 0)); found {
			alias = &value
		}
		checkQueryBuilder(call, alias, modelName, scope, context)
		return
	}
	detail := typeormPolicyMissingEvidence(operation, args, scope, context)
	if detail != "" {
		context.Report(name, typeormPolicyRuleId, secmisc.ScopeMessage(modelName, detail), "", nil)
	}
}

// TypeormPolicyNamespace is the `import * as` namespace of typeorm-policy.ts (its `checks` export). The brief names it Namespace for all four
// policy files; one package cannot hold four, so the file prefix is added.
var TypeormPolicyNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(typeormPolicyCheck)}
