// Port of lib/security/scope/knex-policy.ts.
//
// `knex-scope-unverified`: an awaited Knex query on a table that `knexScopes` protects must pin the
// configured column to the trusted authorization helper with `.where({ column: value })`,
// `.where(column, value)` or `.where(column, '=', value)`. Needs resolved knex types.
package scopedrizzle

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const knexPolicyRuleId = "knex-scope-unverified"

var knexScopes = rule.NewKey[*scopeTable]("scopedrizzle.knex-scopes")

var scopingSteps = setOf("where", "andWhere")

const storedReason = "Builder stored before execution; verify its scope."

// Steps that replace or widen the WHERE, or hand the builder to other code.
var widening = jsre.MustCompile(`^(?:or[A-Z]|union|clear|modify$|with(?!Schema$))`, "")

func scopedPredicate(candidate step, target tableTarget, scope *scopePolicy, context *model.SecurityRuleContext, requireQualifier bool) bool {
	typeChecker := context.Checker
	if requireQualifier && target.unknownAlias {
		return false
	}
	table := unqualifiedTable(target.table)
	var qualifiers []string
	hasAlias := target.hasAlias && target.alias != ""
	if hasAlias {
		qualifiers = []string{target.alias}
	} else {
		qualifiers = []string{target.table, table}
	}
	var syntax secmisc.FilterSyntax
	if requireQualifier {
		fieldKeys := jskit.NewSet[string]()
		for _, qualifier := range qualifiers {
			fieldKeys.Add(qualifier + "." + scope.Field)
		}
		syntax = secmisc.FilterSyntax{FieldKeys: fieldKeys}
	} else {
		plainQualifiers := []string{target.table, table}
		if hasAlias {
			plainQualifiers = append(plainQualifiers, target.alias)
		}
		syntax = secmisc.PlainSyntax(scope.Field, plainQualifiers)
	}
	arguments := tsx.Arguments(candidate.call)
	first := argumentAt(arguments, 0)
	second := argumentAt(arguments, 1)
	third := argumentAt(arguments, 2)
	if len(arguments) == 1 {
		return secmisc.ScopedFilter(first, scope.policy, typeChecker, syntax)
	}
	column, _ := stringValue(first)
	var value *ast.Node
	if len(arguments) == 2 {
		value = second
	} else if operator, ok := stringValue(second); ok && operator == "=" {
		value = third
	}
	if column == "" || !syntax.FieldKeys.Has(column) || value == nil || len(arguments) > 3 {
		return false
	}
	return scalar(typeChecker.GetTypeAtLocation(value), false) && trustedValue(value, scope, typeChecker)
}

// knexEvidence is the `{ detail, contextualReason? }` object missingEvidence returns; contextualReason is "" for undefined.
type knexEvidence struct {
	detail           string
	contextualReason string
}

// knexMissingEvidence is missingEvidence of knex-policy.ts (drizzle-policy.ts and others have their own); nil is undefined.
func knexMissingEvidence(query *knexQuery, target tableTarget, scope *scopePolicy, context *model.SecurityRuleContext, insideComposition bool) *knexEvidence {
	typeChecker := context.Checker
	if !context.StrictNullChecks() {
		return &knexEvidence{detail: "Enable strictNullChecks to verify the scope value."}
	}
	names := make([]string, len(query.steps))
	for index, candidate := range query.steps {
		names[index] = candidate.name
	}
	containsName := func(name string) bool { return someOf(names, func(candidate string) bool { return candidate == name }) }
	findStep := func(name string) *step {
		if index := findIndexOf(query.steps, func(candidate step) bool { return candidate.name == name }); index >= 0 {
			return &query.steps[index]
		}
		return nil
	}
	if insert := findStep("insert"); insert != nil {
		data := plain(argumentAt(tsx.Arguments(insert.call), 0))
		rows := []*ast.Node{data}
		if data != nil && ast.IsArrayLiteralExpression(data) {
			rows = data.Elements()
		}
		if len(rows) == 0 || !everyOf(rows, func(row *ast.Node) bool { return secmisc.ScopedDocument(row, scope.policy, typeChecker, true) }) {
			return &knexEvidence{detail: "Each inserted row needs " + scope.Field + " set by the configured authorization function."}
		}
		if containsName("onConflict") && containsName("merge") {
			return &knexEvidence{detail: "Check that the conflict target identifies a row in the authorized scope and the merge preserves it."}
		}
		return nil
	}
	if update := findStep("update"); update != nil &&
		// `update(data, returning, options)`: only the first argument assigns values.
		!(len(tsx.Arguments(update.call)) >= 1 && secmisc.ScopedDocument(tsx.Arguments(update.call)[0], scope.policy, typeChecker, false)) {
		return &knexEvidence{detail: "Verify the update preserves the authorized scope with an explicit object."}
	}
	if containsName("truncate") {
		return &knexEvidence{detail: "Truncating removes every tenant's rows."}
	}
	verified := someOf(query.steps, func(candidate step) bool {
		return scopingSteps[candidate.name] && scopedPredicate(candidate, target, scope, context, target.requireQualifier)
	})
	widened := someOf(query.steps, widensScope)
	joined := !insideComposition && someOf(names, func(name string) bool { return knexJoins.Test(name) })
	if verified && !widened && !joined {
		return nil
	}
	evidence := &knexEvidence{
		detail: "Constrain the query with where('" +
			scope.Field +
			"', <authorized scope>) from the configured authorization function.",
	}
	if verified && (widened || joined) {
		evidence.contextualReason = "Review OR conditions, joins and composed builders for the configured scope."
	}
	return evidence
}

func unqualifiedTable(table string) string {
	return table[strings.LastIndex(table, ".")+1:]
}

type selectedSchemaKind int

const (
	// selectedSchemaUndefined means no explicit schema.
	selectedSchemaUndefined selectedSchemaKind = iota
	// selectedSchemaNull means a withSchema argument could not be resolved.
	selectedSchemaNull
	selectedSchemaName
)

// selectedSchema is SelectedSchema = string | null | undefined.
type selectedSchema struct {
	kind selectedSchemaKind
	name string
}

func selectSchema(withSchema *step, context *model.SecurityRuleContext) selectedSchema {
	if withSchema == nil {
		return selectedSchema{}
	}
	var argument *ast.Node
	if first := argumentAt(tsx.Arguments(withSchema.call), 0); first != nil {
		argument = ast.SkipOuterExpressions(first, ast.OEKAll)
	}
	value := argument
	if argument != nil && ast.IsIdentifier(argument) {
		value = sharedmisc.ConstInitializer(argument, context.Checker)
	}
	if schema, _ := stringValue(value); schema != "" && sqlIdentifier.Test(schema) {
		return selectedSchema{kind: selectedSchemaName, name: schema}
	}
	return selectedSchema{kind: selectedSchemaNull}
}

func policyNames(scopes *scopeTable, table string, schema selectedSchema) []string {
	exact := table
	if schema.kind == selectedSchemaName && !strings.Contains(table, ".") {
		exact = schema.name + "." + table
	}
	explicit := strings.Contains(table, ".") || schema.kind == selectedSchemaName
	if explicit || (schema.kind == selectedSchemaUndefined && scopes.hasOwn(table)) {
		selected := unqualifiedTable(table)
		if scopes.hasOwn(exact) {
			selected = exact
		}
		if scopes.hasOwn(selected) {
			return []string{selected}
		}
		return []string{}
	}
	names := []string{}
	for _, name := range scopes.names {
		if name == table || strings.HasSuffix(name, "."+table) {
			names = append(names, name)
		}
	}
	return names
}

func widensScope(candidate step) bool {
	if widening.Test(candidate.name) {
		return true
	}
	if candidate.name != "whereRaw" && candidate.name != "andWhereRaw" {
		return false
	}
	sql, ok := stringValue(argumentAt(tsx.Arguments(candidate.call), 0))
	if !ok {
		return true
	}
	return hasRawScopeDisjunction(sql)
}

func directlyJoinedTables(candidate step, context *model.SecurityRuleContext) []tableTarget {
	if candidate.name != "joinRaw" {
		return readTableReferences(argumentAt(tsx.Arguments(candidate.call), 0), context)
	}
	sql, _ := stringValue(argumentAt(tsx.Arguments(candidate.call), 0))
	if sql == "" {
		return []tableTarget{}
	}
	targets := []tableTarget{}
	for _, table := range rawJoinedTables(sql) {
		targets = append(targets, tableTarget{table: table})
	}
	return targets
}

func opaqueJoin(candidate step, scope *scopePolicy) bool {
	arguments := tsx.Arguments(candidate.call)
	left := argumentAt(arguments, 1)
	operatorOrRight := argumentAt(arguments, 2)
	explicitRight := argumentAt(arguments, 3)
	if left == nil {
		return candidate.name != "crossJoin"
	}
	if len(arguments) != 3 && len(arguments) != 4 {
		return true
	}
	right := explicitRight
	if right == nil {
		right = operatorOrRight
	}
	// An equality on the scope column could carry the scope through the other side.
	simpleOtherColumn := func(argument *ast.Node) bool {
		column, _ := stringValue(argument)
		return column != "" && unqualifiedTable(column) != scope.Field
	}
	operator, hasOperator := stringValue(operatorOrRight)
	return (explicitRight != nil && (!hasOperator || operator != "=")) ||
		!simpleOtherColumn(left) ||
		!simpleOtherColumn(right)
}

func uncertainTable(target tableTarget, name string, schema selectedSchema) bool {
	return schema.kind == selectedSchemaNull ||
		target.maybeOverridden ||
		(schema.kind != selectedSchemaName && !strings.Contains(target.table, ".") && strings.Contains(name, "."))
}

func knexPolicyCheck(call *ast.Node, context *model.SecurityRuleContext) {
	scopes := scopeTableOf(context.Scan, knexScopes, "knexScopes")
	if scopes == nil || ast.IsOptionalChain(call) {
		return
	}
	if !executedTop(call, context) {
		checkStoredBuilder(call, scopes, context)
		return
	}
	if query := readQuery(call, context, nil); query != nil {
		checkQuery(query, scopes, context, queryCheckState{visited: map[*ast.Node]bool{}})
	}
}

// The statements between storing a builder and running it can add, or conditionally skip, its scope.
func checkStoredBuilder(call *ast.Node, scopes *scopeTable, context *model.SecurityRuleContext) {
	storedBuilderSteps(call, context, scopingSteps, func(laterSteps []step) {
		if query := readQuery(call, context, laterSteps); query != nil {
			checkQuery(query, scopes, context, queryCheckState{visited: map[*ast.Node]bool{}, storedBeforeExecution: true})
		}
	})
}

// queryCheckState is QueryCheckState; the TypeScript defaults are filled in by the callers (visited is a new Set).
type queryCheckState struct {
	insideComposition     bool
	visited               map[*ast.Node]bool
	storedBeforeExecution bool
}

func checkQuery(query *knexQuery, scopes *scopeTable, context *model.SecurityRuleContext, state queryCheckState) {
	if state.visited[query.site] {
		return
	}
	state.visited[query.site] = true
	checkBuilder := func(builder *ast.Node) {
		if nested := readQuery(builder, context, nil); nested != nil {
			checkQuery(nested, scopes, context, queryCheckState{insideComposition: true, visited: state.visited})
		}
	}
	nestedReason := ""
	if state.insideComposition {
		nestedReason = "Verify the scope applied to this branch of the composed query."
	} else if state.storedBeforeExecution {
		nestedReason = storedReason
	}
	var withSchema *step
	for index := len(query.steps) - 1; index >= 0; index-- {
		if query.steps[index].name == "withSchema" {
			withSchema = &query.steps[index]
			break
		}
	}
	schema := selectSchema(withSchema, context)
	for _, target := range query.tables {
		for _, name := range policyNames(scopes, target.table, schema) {
			evidence := knexMissingEvidence(query, target, scopes.get(name), context, state.insideComposition)
			if evidence == nil {
				continue
			}
			reason := ""
			if uncertainTable(target, name, schema) {
				reason = "Verify the effective table alias and schema selected by the query."
			}
			contextualReason := evidence.contextualReason
			if contextualReason == "" {
				contextualReason = reason
			}
			if contextualReason == "" {
				contextualReason = nestedReason
			}
			context.Report(
				query.site,
				knexPolicyRuleId,
				secmisc.ScopeMessage(name, evidence.detail),
				contextualReason,
				nil,
			)
		}
	}
	reportJoins(query, scopes, context, checkBuilder, nestedReason)
}

func checkComposedStep(join step, context *model.SecurityRuleContext, checkBuilder func(builder *ast.Node)) {
	arguments := tsx.Arguments(join.call)
	if join.name == "union" || join.name == "unionAll" {
		for _, branch := range arguments {
			for _, builder := range composedBuilders(branch, context) {
				checkBuilder(builder)
			}
		}
		return
	}
	if join.name != "joinRaw" && knexJoins.Test(join.name) {
		for _, builder := range composedBuilders(argumentAt(arguments, 0), context) {
			checkBuilder(builder)
		}
	}
}

func reportJoins(query *knexQuery, scopes *scopeTable, context *model.SecurityRuleContext, checkBuilder func(builder *ast.Node), nestedReason string) {
	widened := someOf(query.steps, func(candidate step) bool { return widensScope(candidate) || candidate.name == "joinRaw" })
	var joinSchema selectedSchema
	for _, join := range query.steps {
		if join.name == "withSchema" {
			joinSchema = selectSchema(&join, context)
		}
		checkComposedStep(join, context, checkBuilder)
		if !knexJoins.Test(join.name) {
			continue
		}
		schema := joinSchema
		if join.name == "joinRaw" {
			schema = selectedSchema{}
		}
		for _, target := range directlyJoinedTables(join, context) {
			reportJoinedTarget(query, target, joinedTargetState{join: join, schema: schema, widened: widened, scopes: scopes, nestedReason: nestedReason}, context)
		}
	}
}

// joinedTargetState is the destructured options object of reportJoinedTarget.
type joinedTargetState struct {
	join         step
	schema       selectedSchema
	widened      bool
	scopes       *scopeTable
	nestedReason string
}

func reportJoinedTarget(query *knexQuery, target tableTarget, state joinedTargetState, context *model.SecurityRuleContext) {
	for _, name := range policyNames(state.scopes, target.table, state.schema) {
		scope := state.scopes.get(name)
		verified := context.StrictNullChecks() &&
			someOf(query.steps, func(candidate step) bool {
				return scopingSteps[candidate.name] && scopedPredicate(candidate, target, scope, context, true)
			})
		if verified && !state.widened {
			continue
		}
		contextual := (verified && state.widened) ||
			state.join.name == "joinRaw" ||
			opaqueJoin(state.join, scope) ||
			uncertainTable(target, name, state.schema)
		joinedName := target.table
		if target.hasAlias {
			joinedName = target.alias
		}
		reason := state.nestedReason
		if contextual {
			reason = "Review raw, composed, or scope-dependent join conditions and schemas separately."
		}
		context.Report(
			query.site,
			knexPolicyRuleId,
			secmisc.ScopeMessage(name, "Constrain the joined table "+joinedName+" to the configured scope."),
			reason,
			nil,
		)
	}
}

// KnexPolicyNamespace is the `import * as` namespace of knex-policy.ts. The brief names it Namespace for eight files; one
// package cannot hold eight, so the file prefix is added.
var KnexPolicyNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(knexPolicyCheck)}
