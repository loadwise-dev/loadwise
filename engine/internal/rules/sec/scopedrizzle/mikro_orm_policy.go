// Port of lib/security/scope/mikro-orm-policy.ts.
//
// `mikro-orm-scope-unverified`: an EntityManager or EntityRepository call on an entity that
// `mikroOrmScopes` protects must pin the configured property to the trusted authorization helper. An
// entity's default `@Filter` can provide the same evidence unless the call overrides `filters`.
// Needs resolved @mikro-orm types.
package scopedrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const mikroOrmPolicyRuleId = "mikro-orm-scope-unverified"

var mikroOrmScopes = rule.NewKey[*scopeTable]("scopedrizzle.mikro-orm-scopes")

var managers = jskit.SetOf("EntityManager", "SqlEntityManager")
var repositories = jskit.SetOf("EntityRepository", "SqlEntityRepository")

// `em.find(Invoice, where, options)`; repositories drop the entity argument.
var whereCalls = jskit.SetOf(
	"find",
	"findOne",
	"findOneOrFail",
	"findAndCount",
	"count",
	"nativeDelete",
	"nativeUpdate",
)

var mikroOrmPackagePath = jsre.MustCompile(`\/node_modules\/@mikro-orm\/`, "")

func inMikroOrm(declaration *ast.Node) bool {
	return mikroOrmPackagePath.Test(system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName()))
}

// ownerClass returns "" for undefined.
func ownerClass(name *ast.Node, typeChecker *checker.Checker) string {
	declaration := secmisc.ResolvedDeclaration(name, typeChecker)
	var owner *ast.Node
	if declaration != nil {
		owner = tsx.Parent(declaration)
	}
	if declaration != nil && owner != nil && ast.IsClassDeclaration(owner) && owner.Name() != nil && inMikroOrm(declaration) {
		return owner.Name().Text()
	}
	return ""
}

// The `Invoice` class for an `EntityRepository<Invoice>` or a class extending it. nil is undefined.
func repositoryEntity(typ *checker.Type, typeChecker *checker.Checker, depth int) *ast.Node {
	symbol := typ.Symbol()
	if symbol == nil || depth > 3 {
		return nil
	}
	declarations := symbol.Declarations
	if repositories[symbol.Name] && len(declarations) > 0 && everyOf(declarations, inMikroOrm) {
		// TypeScript answers for any type; typescript-go panics on one that is not a reference. The guard keeps the file analysed.
		if typ.ObjectFlags()&checker.ObjectFlagsReference == 0 {
			return nil
		}
		typeArguments := typeChecker.GetTypeArguments(typ)
		if len(typeArguments) == 0 {
			return nil
		}
		entitySymbol := typeArguments[0].Symbol()
		if entitySymbol == nil {
			return nil
		}
		index := findIndexOf(entitySymbol.Declarations, ast.IsClassDeclaration)
		if index < 0 {
			return nil
		}
		return entitySymbol.Declarations[index]
	}
	if !someOf(declarations, ast.IsClassDeclaration) {
		return nil
	}
	for _, base := range typeChecker.GetBaseTypes(typ) {
		if entity := repositoryEntity(base, typeChecker, depth+1); entity != nil {
			return entity
		}
	}
	return nil
}

// `@Filter({ name, cond, default: true })` on the entity class.
func hasScopedDefaultFilter(declaration *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) bool {
	if declaration == nil || !ast.IsClassDeclaration(declaration) {
		return false
	}
	return someOf(perfanalysis.DecoratorsOf(declaration), func(decorator *ast.Node) bool {
		call := perfanalysis.DecoratorCall(decorator)
		var options *jskit.Map[string, *ast.Node]
		if call != nil && call.Name == "Filter" {
			options = secmisc.ObjectEntries(argumentAt(call.Args, 0), typeChecker, nil)
		}
		var defaultValue *ast.Node
		if options != nil {
			defaultValue, _ = options.Get("default")
		}
		if defaultValue == nil || defaultValue.Kind != ast.KindTrueKeyword {
			return false
		}
		conditionValue, _ := options.Get("cond")
		condition := plain(conditionValue)
		if condition == nil {
			return false
		}
		predicate := condition
		if ast.IsArrowFunction(condition) {
			predicate = condition.Body()
		}
		return !ast.IsBlock(predicate) && secmisc.ScopedFilter(predicate, scope.policy, typeChecker, secmisc.MongoSyntax(scope.Field))
	})
}

// optionsOf is `optionsOf(operation, args, checker)`: nil is undefined (the options are opaque).
func optionsOf(operation string, args []*ast.Node, typeChecker *checker.Checker) *jskit.Map[string, *ast.Node] {
	index := 1
	if operation == "findAll" {
		index = 0
	} else if operation == "nativeUpdate" {
		index = 2
	}
	if argument := argumentAt(args, index); argument != nil {
		return secmisc.ObjectEntries(argument, typeChecker, nil)
	}
	return jskit.NewMap[string, *ast.Node]()
}

// mikroOrmMissingEvidence is missingEvidence of mikro-orm-policy.ts; "" is undefined.
func mikroOrmMissingEvidence(operation string, args []*ast.Node, scope *scopePolicy, typeChecker *checker.Checker) string {
	var where *ast.Node
	if operation == "findAll" {
		if entries := secmisc.ObjectEntries(argumentAt(args, 0), typeChecker, nil); entries != nil {
			where, _ = entries.Get("where")
		}
	} else {
		where = argumentAt(args, 0)
	}
	if options := optionsOf(operation, args, typeChecker); options != nil && options.Has("populate") {
		return "The query populates relations. Verify their scope separately."
	}
	var filter *ast.Node
	if where != nil {
		filter = plain(where)
	}
	if filter != nil && !ast.IsObjectLiteralExpression(filter) {
		return "A primary key lookup does not prove the scope. Filter by the key and " + scope.Field + "."
	}
	if !secmisc.ScopedFilter(where, scope.policy, typeChecker, secmisc.MongoSyntax(scope.Field)) {
		return "Constrain the filter on " + scope.Field + " to the scalar returned by the configured authorization function."
	}
	if operation == "nativeUpdate" && !secmisc.ScopedDocument(argumentAt(args, 1), scope.policy, typeChecker, false) {
		return "Verify the update preserves the authorized scope with explicit values."
	}
	return ""
}

func mikroOrmPolicyCheck(call *ast.Node, context *model.SecurityRuleContext) {
	scopes := scopeTableOf(context.Scan, mikroOrmScopes, "mikroOrmScopes")
	operation := methodName(call)
	receiver := secmisc.ReceiverOf(call)
	if scopes == nil || operation == "" || receiver == nil || ast.IsOptionalChain(call) {
		return
	}
	if !whereCalls[operation] && operation != "findAll" {
		return
	}
	typeChecker := context.Checker
	access := expressionOf(call)
	site := access
	if ast.IsPropertyAccessExpression(access) {
		site = access.Name()
	}
	owner := ownerClass(site, typeChecker)
	entityModel := ""
	var entity *ast.Node
	args := tsx.Arguments(call)
	if owner != "" && managers[owner] {
		entityModel, _ = secmisc.EntityName(argumentAt(args, 0), typeChecker)
		target := plain(argumentAt(args, 0))
		if target != nil && ast.IsIdentifier(target) {
			entity = secmisc.ResolvedDeclaration(target, typeChecker)
		}
		args = sliceFrom(args, 1)
	} else if owner != "" && repositories[owner] {
		entity = repositoryEntity(typeChecker.GetTypeAtLocation(receiver), typeChecker, 0)
		if entity != nil && ast.IsClassDeclaration(entity) && entity.Name() != nil {
			entityModel = entity.Name().Text()
		}
	}
	if entityModel == "" || !scopes.hasOwn(entityModel) {
		return
	}
	if hasScopedDefaultFilter(entity, scopes.get(entityModel), typeChecker) {
		// `=== false`: an opaque options object (undefined) does not count.
		if options := optionsOf(operation, args, typeChecker); options != nil && !options.Has("filters") {
			return
		}
	}
	detail := "Enable strictNullChecks to verify the scope value."
	if context.StrictNullChecks() {
		detail = mikroOrmMissingEvidence(operation, args, scopes.get(entityModel), typeChecker)
	}
	if detail != "" {
		context.Report(site, mikroOrmPolicyRuleId, secmisc.ScopeMessage(entityModel, detail), "", nil)
	}
}

// MikroOrmPolicyNamespace is the `import * as` namespace of mikro-orm-policy.ts. The brief names it Namespace for eight files; one
// package cannot hold eight, so the file prefix is added.
var MikroOrmPolicyNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(mikroOrmPolicyCheck)}
