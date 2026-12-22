// Port of lib/security/scope/kysely-policy.ts.
package scopedrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const kyselyPolicyRuleId = "kysely-scope-unverified"

var kyselyScopes = rule.NewKey[*scopeTable]("scopedrizzle.kysely-scopes")

var kyselyPackageNames = []string{"kysely"}
var selectBuilderTypes = []string{"SelectQueryBuilder"}
var executors = jskit.SetOf("execute", "executeTakeFirst", "executeTakeFirstOrThrow")

// `'invoice'` or `'invoice as i'`: the table and its optional alias.
var joinedTableName = jsre.MustCompile(`^([a-z_]\w*)(?:\s+as\s+([a-z_]\w*))?$`, "i")
var joins = jskit.SetOf(
	"crossJoin",
	"crossJoinLateral",
	"fullJoin",
	"innerJoin",
	"innerJoinLateral",
	"leftJoin",
	"leftJoinLateral",
	"rightJoin",
)
var composedSources = jskit.SetOf("$if", "except", "exceptAll", "intersect", "intersectAll", "union", "unionAll")
var projectedColumn = jsre.MustCompile(`^[\w]+(?:\.[\w]+)?$`, "")

// possibleScopeSource is `(table: string | undefined) => boolean`; "" is undefined.
type possibleScopeSource func(table string) bool

// kyselySimpleProjection is simpleProjection of kysely-policy.ts (drizzle-policy.ts has its own).
func kyselySimpleProjection(argument *ast.Node) bool {
	expression := plain(argument)
	if expression == nil {
		return false
	}
	columns := []*ast.Node{expression}
	if ast.IsArrayLiteralExpression(expression) {
		columns = expression.Elements()
	}
	return len(columns) > 0 && everyOf(columns, func(column *ast.Node) bool {
		text, _ := stringValue(column)
		return projectedColumn.Test(text)
	})
}

// kyselyChain is the object readChain returns. A source is "" for undefined.
type kyselyChain struct {
	root        *ast.Node
	predicates  []*ast.Node
	projections []*ast.Node
	sources     []string
	opaque      bool
}

// joinedTableOf is `joinedTableName.exec(stringValue(argument) ?? ”)`.
func joinedTableOf(argument *ast.Node) *jsre.Match {
	text, _ := stringValue(argument)
	return joinedTableName.Exec(text)
}

// joinedTableGroup is `match?.[group]`: "" for undefined.
func joinedTableGroup(match *jsre.Match, group int) string {
	if match == nil {
		return ""
	}
	value, _ := match.Group(group)
	return value
}

func readChain(receiver *ast.Node, typeChecker *checker.Checker, context *model.SecurityRuleContext) *kyselyChain {
	chain := &kyselyChain{}
	visited := map[*ast.Node]bool{}
	current := plain(receiver)
	for current != nil && !visited[current] {
		visited[current] = true
		if ast.IsIdentifier(current) {
			var declaration *ast.Node
			if symbol := typeChecker.GetSymbolAtLocation(current); symbol != nil {
				declaration = symbol.ValueDeclaration
			}
			if declaration == nil || !ast.IsVariableDeclaration(declaration) {
				break
			}
			if !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
				break
			}
			chain.opaque = true
			current = plain(declaration.Initializer())
			continue
		}
		if !ast.IsCallExpression(current) || !ast.IsPropertyAccessExpression(expressionOf(current)) {
			break
		}
		access := expressionOf(current)
		if !perfanalysis.DeclaredInPackage(context.FS(), access, typeChecker, kyselyPackageNames) {
			break
		}
		name := access.Name().Text()
		arguments := tsx.Arguments(current)
		if name == "selectFrom" {
			chain.root = current
			return chain
		}
		if joins[name] {
			chain.sources = append(chain.sources, joinedTableGroup(joinedTableOf(argumentAt(arguments, 0)), 1))
		}
		if composedSources[name] {
			chain.sources = append(chain.sources, "")
		}
		if name == "where" {
			chain.predicates = append(chain.predicates, current)
		} else if name == "select" && len(arguments) == 1 {
			if !kyselySimpleProjection(argumentAt(arguments, 0)) {
				chain.projections = append(chain.projections, current)
				chain.opaque = true
			}
		} else if name != "selectAll" || len(arguments) > 0 {
			chain.opaque = true
		}
		current = plain(expressionOf(access))
	}
	return nil
}

func isSelectBuilder(node *ast.Node, typeChecker *checker.Checker) bool {
	return perfanalysis.TypeFromPackage(typeChecker.GetTypeAtLocation(node), kyselyPackageNames, selectBuilderTypes)
}

// visitReturns returns true where the TypeScript returns true, false for undefined.
func visitReturns(body *ast.Node, visit func(node *ast.Node) bool) bool {
	if ast.IsReturnStatement(body) {
		return body.Expression() != nil && visit(body.Expression())
	}
	if ast.IsFunctionLike(body) || ast.IsClassLike(body) {
		return false
	}
	return tsx.ForEachChildUntil(body, func(child *ast.Node) bool { return visitReturns(child, visit) })
}

func nestedReadMayReachScope(chain *kyselyChain, typeChecker *checker.Checker, isScopeSource possibleScopeSource, context *model.SecurityRuleContext) bool {
	visited := map[*ast.Node]bool{}
	var visit func(node *ast.Node) bool
	readArguments := func(call *ast.Node) bool {
		return someOf(tsx.Arguments(call), func(argument *ast.Node) bool { return visit(argument) })
	}
	readNestedOperands := func(query *kyselyChain) bool {
		return someOf(query.predicates, readArguments) || someOf(query.projections, readArguments)
	}
	visit = func(node *ast.Node) bool {
		if visited[node] {
			return false
		}
		visited[node] = true
		if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) {
			if ast.IsBlock(node.Body()) {
				return visitReturns(node.Body(), visit)
			}
			return visit(node.Body())
		}
		if ast.IsCallExpression(node) || ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node) {
			query := readChain(node, typeChecker, context)
			if query != nil {
				rootArguments := tsx.Arguments(query.root)
				table := joinedTableGroup(joinedTableOf(argumentAt(rootArguments, 0)), 1)
				if len(rootArguments) != 1 || isScopeSource(table) || someOf(query.sources, func(source string) bool { return isScopeSource(source) }) {
					return true
				}
				// Const aliases can move the builder's operands outside the current syntax tree.
				if readNestedOperands(query) {
					return true
				}
			} else if isSelectBuilder(node, typeChecker) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return readNestedOperands(chain)
}

func kyselyPolicyCheck(call *ast.Node, context *model.SecurityRuleContext) {
	scopes := scopeTableOf(context.Scan, kyselyScopes, "kyselyScopes")
	access := expressionOf(call)
	typeChecker := context.Checker
	if scopes == nil || !ast.IsPropertyAccessExpression(access) || !executors[access.Name().Text()] {
		return
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), access, typeChecker, kyselyPackageNames) {
		return
	}
	chain := readChain(expressionOf(access), typeChecker, context)
	dynamicTableReason := "Static table identity is needed to verify the Kysely row scope."
	complexQueryReason := "Review Kysely query composition before relying on the configured row scope."
	message := "This Kysely read has no verified predicate for the configured row scope."
	if chain == nil {
		if isSelectBuilder(expressionOf(access), typeChecker) {
			context.Report(access.Name(), kyselyPolicyRuleId, message, dynamicTableReason, nil)
		}
		return
	}

	var root *jsre.Match
	if rootArguments := tsx.Arguments(chain.root); len(rootArguments) == 1 {
		root = joinedTableOf(rootArguments[0])
	}
	table := joinedTableGroup(root, 1)
	if table == "" {
		context.Report(access.Name(), kyselyPolicyRuleId, message, dynamicTableReason, nil)
		return
	}
	isScopeSource := possibleScopeSource(func(source string) bool { return source == "" || scopes.hasOwn(source) })
	nestedRead := func() bool { return nestedReadMayReachScope(chain, typeChecker, isScopeSource, context) }
	if !scopes.hasOwn(table) {
		if someOf(chain.sources, func(source string) bool { return isScopeSource(source) }) || nestedRead() {
			context.Report(access.Name(), kyselyPolicyRuleId, message, complexQueryReason, nil)
		}
		return
	}
	scope := scopes.get(table)
	// An aliased table is referenced through its alias; the bare column also resolves to it.
	alias := joinedTableGroup(root, 2)
	if alias == "" {
		alias = table
	}
	scopeFields := jskit.NewSet(scope.Field, table+"."+scope.Field, alias+"."+scope.Field)

	opaque := chain.opaque || !context.StrictNullChecks()
	verified := false
	for _, predicate := range chain.predicates {
		predicateArguments := tsx.Arguments(predicate)
		column := argumentAt(predicateArguments, 0)
		comparison := argumentAt(predicateArguments, 1)
		argument := argumentAt(predicateArguments, 2)
		field, _ := stringValue(column)
		if len(predicateArguments) == 3 && field != "" && !scopeFields.Has(field) {
			continue
		}
		value := plain(argument)
		comparisonText, hasComparison := stringValue(comparison)
		if len(predicateArguments) != 3 ||
			field == "" ||
			!hasComparison || comparisonText != "=" ||
			value == nil ||
			ast.IsAsExpression(value) ||
			value.Kind == ast.KindTypeAssertionExpression ||
			!scalar(typeChecker.GetTypeAtLocation(value), false) {
			opaque = true
			continue
		}
		verified = verified || (scopeFields.Has(field) && trustedValue(value, scope, typeChecker))
	}
	if verified && !opaque && !nestedRead() {
		return
	}
	reason := ""
	if opaque || verified {
		reason = complexQueryReason
	}
	context.Report(access.Name(), kyselyPolicyRuleId, message, reason, nil)
}

// KyselyPolicyNamespace is the `import * as` namespace of kysely-policy.ts. The brief names it Namespace for eight files; one
// package cannot hold eight, so the file prefix is added.
var KyselyPolicyNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(kyselyPolicyCheck)}
