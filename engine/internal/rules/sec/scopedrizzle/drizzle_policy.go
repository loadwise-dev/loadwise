// Port of lib/security/scope/drizzle-policy.ts.
//
// `drizzle-scope-unverified`: an executed Drizzle query over a table that the performance
// policy protects must constrain the configured column to the trusted authorization function. Needs
// resolved drizzle-orm types.
package scopedrizzle

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestsequelize"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var drizzleScopes = rule.NewKey[*scopeTable]("scopedrizzle.drizzle-scopes")

var conditionDeclaration = jsre.MustCompile(`\/node_modules\/drizzle-orm\/sql\/expressions\/conditions\.d\.[cm]?ts$`, "")
var drizzleOrmModule = jsre.MustCompile(`^drizzle-orm(?:\/|$)`, "")
var operators = jskit.SetOf("eq", "ne", "and", "or")

var supportedSteps = jskit.SetOf(
	"from",
	"set",
	"where",
	"returning",
	"$dynamic",
	"orderBy",
	"limit",
	"offset",
	"execute",
	"run",
	"all",
	"get",
)

// An upsert's `onConflictDoUpdate` can rewrite the scope column, so it stays a shape to review.
var insertSteps = jskit.SetOf("values", "returning", "execute", "run", "all", "get")

// A plain identifier: the column is written as `table.field` instead of `table["field"]`.
var identifierName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// protectedTable returns "" for undefined (a table name is never empty).
func protectedTable(expression *ast.Node, scopes *scopeTable, typeChecker *checker.Checker) string {
	node := plain(expression)
	visited := map[*ast.Node]bool{}
	for node != nil {
		binding := perfanalysis.ScopeEvidence().ImportedMember(node, typeChecker)
		if binding != nil && scopes.hasOwn(binding.Exported) {
			if scope := scopes.get(binding.Exported); scope.tableFromIsString && scope.tableFrom == binding.From {
				return binding.Exported
			}
		}
		if !ast.IsIdentifier(node) {
			return ""
		}
		var variable *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(node); symbol != nil {
			variable = symbol.ValueDeclaration
		}
		if variable == nil ||
			!ast.IsVariableDeclaration(variable) ||
			visited[variable] ||
			variable.Parent.Flags&ast.NodeFlagsConst == 0 {
			return ""
		}
		visited[variable] = true
		node = plain(variable.Initializer())
	}
	return ""
}

// genuineOperator returns "" for undefined.
func genuineOperator(call *ast.Node, typeChecker *checker.Checker) string {
	target := plain(expressionOf(call))
	imported := perfanalysis.ScopeEvidence().ImportedMember(target, typeChecker)
	if imported == nil || !drizzleOrmModule.Test(imported.From) || !operators[imported.Exported] {
		return ""
	}
	name := target
	if ast.IsPropertyAccessExpression(target) {
		name = target.Name()
	}
	if !ast.IsIdentifier(name) {
		return ""
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.Name != imported.Exported || len(symbol.Declarations) == 0 {
		return ""
	}
	if everyOf(symbol.Declarations, func(declaration *ast.Node) bool {
		// `'name' in node`: a declaration that has no name member has no name either.
		name := declaration.Name()
		return name != nil &&
			(ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) &&
			name.Text() == symbol.Name &&
			conditionDeclaration.Test(system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName()))
	}) {
		return symbol.Name
	}
	return ""
}

// tableColumn returns "" for undefined (an empty column name is falsy for every caller).
func tableColumn(expression *ast.Node, table string, scopes *scopeTable, typeChecker *checker.Checker) string {
	access := plain(expression)
	if access == nil {
		return ""
	}
	dot := ast.IsPropertyAccessExpression(access)
	if !dot && !ast.IsElementAccessExpression(access) {
		return ""
	}
	var name *ast.Node
	if dot {
		name = access.Name()
	} else if argument := tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression); ast.IsStringLiteralLike(argument) {
		name = argument
	}
	if name == nil || protectedTable(expressionOf(access), scopes, typeChecker) != table {
		return ""
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	typ := typeChecker.GetTypeAtLocation(access)
	if symbol != nil && typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsNever) == 0 {
		return name.Text()
	}
	return ""
}

// scopedCondition: known is false where the TypeScript returns undefined.
func scopedCondition(expression *ast.Node, table string, scopes *scopeTable, typeChecker *checker.Checker) (scoped bool, known bool) {
	predicate := plain(expression)
	if predicate == nil || !ast.IsCallExpression(predicate) || ast.IsOptionalChain(predicate) {
		return false, false
	}
	operator := genuineOperator(predicate, typeChecker)
	parts := tsx.Arguments(predicate)
	if operator == "eq" || operator == "ne" {
		if len(parts) != 2 {
			return false, false
		}
		column := tableColumn(parts[0], table, scopes, typeChecker)
		value := plain(parts[1])
		if column == "" ||
			ast.IsAsExpression(value) ||
			value.Kind == ast.KindTypeAssertionExpression ||
			!scalar(typeChecker.GetTypeAtLocation(value), true) {
			return false, false
		}
		return operator == "eq" && column == scopes.get(table).Field && trustedValue(value, scopes.get(table), typeChecker), true
	}
	if !(operator == "and" || operator == "or") || len(parts) == 0 {
		return false, false
	}
	terms := make([]bool, len(parts))
	for index, part := range parts {
		term, termKnown := scopedCondition(part, table, scopes, typeChecker)
		// Opaque SQL fragments do not establish the boolean structure of the final SQL.
		if !termKnown {
			// Every part is still evaluated in TypeScript (`map`), which has no side effects here.
			return false, false
		}
		terms[index] = term
	}
	if operator == "and" {
		return someOf(terms, func(term bool) bool { return term }), true
	}
	return everyOf(terms, func(term bool) bool { return term }), true
}

func drizzleSimpleProjection(call *ast.Node, table string, scopes *scopeTable, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return true
	}
	entries := fields(arguments[0])
	return len(arguments) == 1 &&
		entries != nil &&
		everyOf(entries.Values(), func(value *ast.Node) bool { return tableColumn(value, table, scopes, typeChecker) != "" })
}

// orderingAndPaginationEvidence returns "" for undefined.
func orderingAndPaginationEvidence(steps []model.DrizzleStep, table string, scopes *scopeTable, typeChecker *checker.Checker) string {
	for _, step := range steps {
		if step.Name == "orderBy" && !everyOf(tsx.Arguments(step.Call), func(value *ast.Node) bool {
			return tableColumn(value, table, scopes, typeChecker) != ""
		}) {
			return "Review ordering expressions outside the protected table."
		}
		if step.Name == "limit" || step.Name == "offset" {
			arguments := tsx.Arguments(step.Call)
			value := plain(argumentAt(arguments, 0))
			if len(arguments) != 1 ||
				value == nil ||
				typeChecker.GetTypeAtLocation(value).Flags()&checker.TypeFlagsNumberLike == 0 ||
				ast.IsAsExpression(value) ||
				value.Kind == ast.KindTypeAssertionExpression {
				return "Review pagination expressions that cannot be verified as numeric values."
			}
		}
	}
	return ""
}

// rootCall is `root.parent.parent`: the call that makes the builder.
func rootCall(root *ast.Node) *ast.Node {
	return tsx.Parent(tsx.Parent(root))
}

// drizzleMissingEvidence returns "" for undefined.
func drizzleMissingEvidence(query *model.DrizzleQuery, context *model.SecurityRuleContext, table string, scopes *scopeTable) string {
	root, steps := query.Root, query.Steps
	typeChecker := context.Checker
	if !context.StrictNullChecks() {
		return "Enable strictNullChecks to verify the scope value."
	}
	if root.Text() == "insert" {
		return insertEvidence(query, table, scopes, typeChecker)
	}
	if !(root.Text() == "select" || root.Text() == "update" || root.Text() == "delete") ||
		someOf(steps, func(step model.DrizzleStep) bool { return !supportedSteps[step.Name] }) {
		return "Review this query shape, including joined tables, projections and statement branches."
	}
	fromSteps := filterSteps(steps, "from")
	if root.Text() == "select" && (len(fromSteps) != 1 || !drizzleSimpleProjection(rootCall(root), table, scopes, typeChecker)) {
		return "Only direct projections of this table have a verified scope."
	}
	if root.Text() != "select" && len(fromSteps) > 0 {
		return "Verify each table involved in this write."
	}
	if orderingEvidence := orderingAndPaginationEvidence(steps, table, scopes, typeChecker); orderingEvidence != "" {
		return orderingEvidence
	}
	if someOf(steps, func(step model.DrizzleStep) bool {
		return step.Name == "returning" && !drizzleSimpleProjection(step.Call, table, scopes, typeChecker)
	}) {
		return "Verify the scope of the returned data."
	}
	// Drizzle overwrites the WHERE when a dynamic builder receives another where() call.
	var where *ast.Node
	if index := findIndexOf(steps, func(step model.DrizzleStep) bool { return step.Name == "where" }); index >= 0 {
		where = steps[index].Call
	}
	whereScoped := false
	if where != nil && len(tsx.Arguments(where)) == 1 {
		whereScoped, _ = scopedCondition(tsx.Arguments(where)[0], table, scopes, typeChecker)
	}
	if where == nil || len(tsx.Arguments(where)) != 1 || !whereScoped {
		field := scopes.get(table).Field
		column := table + "[" + jskit.JSONStringify(field) + "]"
		if identifierName.MatchString(field) {
			column = table + "." + field
		}
		return "Constrain the effective WHERE using eq(" + column + ", <authorized scope>)."
	}
	if root.Text() == "update" {
		assignments := filterSteps(steps, "set")
		if len(assignments) != 1 ||
			len(tsx.Arguments(assignments[0].Call)) != 1 ||
			!scopedData(tsx.Arguments(assignments[0].Call)[0], scopes.get(table), typeChecker, false, false) {
			return "Verify the update preserves the authorized scope using explicit scalar assignments."
		}
	}
	return ""
}

func filterSteps(steps []model.DrizzleStep, name string) []model.DrizzleStep {
	var matching []model.DrizzleStep
	for _, step := range steps {
		if step.Name == name {
			matching = append(matching, step)
		}
	}
	return matching
}

// `insert(table).values(row)` or `.values([row, ...])`: every row sets the scope field from the
// authorization function. Returns "" for undefined.
func insertEvidence(query *model.DrizzleQuery, table string, scopes *scopeTable, typeChecker *checker.Checker) string {
	steps := query.Steps
	values := filterSteps(steps, "values")
	if len(values) != 1 || someOf(steps, func(step model.DrizzleStep) bool { return !insertSteps[step.Name] }) {
		return "Review this query shape, including joined tables, projections and statement branches."
	}
	if someOf(steps, func(step model.DrizzleStep) bool {
		return step.Name == "returning" && !drizzleSimpleProjection(step.Call, table, scopes, typeChecker)
	}) {
		return "Verify the scope of the returned data."
	}
	valueArguments := tsx.Arguments(values[0].Call)
	argument := argumentAt(valueArguments, 0)
	var data *ast.Node
	if argument != nil {
		data = plain(argument)
	}
	// `[data]` holds undefined when there is no argument.
	rows := []*ast.Node{data}
	if data != nil && ast.IsArrayLiteralExpression(data) {
		rows = data.Elements()
	}
	scope := scopes.get(table)
	if len(valueArguments) != 1 ||
		len(rows) == 0 ||
		!everyOf(rows, func(row *ast.Node) bool { return row != nil && scopedData(row, scope, typeChecker, true, false) }) {
		return "Each inserted row needs " + scope.Field + " set by the configured authorization function."
	}
	return ""
}

func checkDrizzlePolicy(query *model.DrizzleQuery, context *model.SecurityRuleContext, scopes *scopeTable) {
	var candidates []*ast.Node
	if query.Root.Text() == "update" || query.Root.Text() == "delete" || query.Root.Text() == "insert" {
		candidates = append(candidates, argumentAt(tsx.Arguments(rootCall(query.Root)), 0))
	}
	for _, step := range query.Steps {
		if step.Name == "from" || strings.HasSuffix(step.Name, "Join") {
			candidates = append(candidates, argumentAt(tsx.Arguments(step.Call), 0))
		}
	}
	tables := jskit.NewSet[string]()
	for _, node := range candidates {
		if table := protectedTable(node, scopes, context.Checker); table != "" {
			tables.Add(table)
		}
	}
	for _, table := range tables.Values() {
		reason := drizzleMissingEvidence(query, context, table, scopes)
		if reason != "" {
			context.Report(
				query.Root,
				"drizzle-scope-unverified",
				table+" scope policy: "+reason,
				"",
				scopeFixEvidence(query.Root, scopes.get(table), context.Checker),
			)
		}
	}
}

func checkDrizzleScope(call *ast.Node, context *model.SecurityRuleContext) {
	scopes := scopeTableOf(context.Scan, drizzleScopes, "drizzleScopes")
	if scopes == nil {
		return
	}
	query := requestsequelize.ExecutedQueryIn(context.FS(), call, context.Checker)
	if query != nil {
		checkDrizzlePolicy(query, context, scopes)
	}
}

// DrizzlePolicyNamespace is the `import * as` namespace of drizzle-policy.ts. The brief names it Namespace for eight files; one
// package cannot hold eight, so the file prefix is added.
var DrizzlePolicyNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(checkDrizzleScope)}
