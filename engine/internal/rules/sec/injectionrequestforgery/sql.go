// The SQL-text rules share one detector. The text argument is assembled here (a template, a `+`
// concatenation, or a local variable built from them) and some runtime part is neither a constant
// fragment (`analyzeFragment`), a number-like value, nor an identifier validated against an
// allowlist or closed regex; or the whole argument is request data. A part traced to the request
// makes the finding default. Assembled text with no traced part is
// contextual: it is usually an internal identifier or a placeholder list, and only a reader can
// tell.
package injectionrequestforgery

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// SqlNamespace holds the SQL checks. One package cannot hold two tables named Namespace, so the file prefix is added.
// The checks are installed by this package's init.
var SqlNamespace model.SecurityCheckModule

const untracedReason = injection.UntracedTextReason
const inlinedBindingsReason = "A Knex builder's `toQuery()` or `toString()` copies its raw fragments into this SQL text and no request value was traced into them; confirm they are fixed, or pass `toSQL()`'s sql and bindings separately."

var prismaUnsafeMethods = stringSet([]string{"$queryRawUnsafe", "$executeRawUnsafe"})
var typeormBuilderMethodNames = []string{
	"where",
	"andWhere",
	"orWhere",
	"having",
	"andHaving",
	"orHaving",
	"orderBy",
	"addOrderBy",
	"groupBy",
	"addGroupBy",
	"select",
	"addSelect",
}
var typeormBuilderMethods = stringSet(typeormBuilderMethodNames)

// Join methods take the joined relation first and the join condition third.
var typeormJoinMethodNames = []string{
	"leftJoin",
	"leftJoinAndSelect",
	"innerJoin",
	"innerJoinAndSelect",
	"leftJoinAndMapOne",
	"leftJoinAndMapMany",
	"innerJoinAndMapOne",
	"innerJoinAndMapMany",
}
var typeormJoinMethods = stringSet(typeormJoinMethodNames)
var knexRawMethodNames = []string{
	"whereRaw",
	"andWhereRaw",
	"orWhereRaw",
	"havingRaw",
	"orHavingRaw",
	"orderByRaw",
	"groupByRaw",
	"joinRaw",
	"fromRaw",
}
var knexRawMethods = stringSet(knexRawMethodNames)
var allSqlMethods = stringSet(
	[]string{"$queryRawUnsafe", "$executeRawUnsafe", "raw"},
	typeormBuilderMethodNames,
	typeormJoinMethodNames,
	knexRawMethodNames,
	[]string{"query", "execute", "literal"},
	sortedKeys(librarySqlMethods),
)

// sortedKeys lists the members of a set; only membership of the result is read, so the order is free.
func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	return keys
}

// messageOf is `messages[ruleId](suffix)`.
func messageOf(ruleID string, suffix string) string {
	switch ruleID {
	case "prisma-raw-unsafe-dynamic":
		return "This raw Prisma query builds SQL text from a runtime value" + suffix + ", which allows SQL injection. Use the tagged form `$queryRaw`...${value}`` so values are bound, and choose identifiers from a fixed allowlist."
	case "typeorm-dynamic-query-text":
		return "This TypeORM query builds SQL text from a runtime value" + suffix + ". Write `:name` in the text and pass `{ name: value }`; pick column names and sort directions from a fixed allowlist."
	case "knex-raw-dynamic-text":
		return "This Knex raw fragment builds SQL text from a runtime value" + suffix + ". Use `?` for values and `??` for identifiers with a bindings array."
	case "mysql-dynamic-query-text":
		return "This MySQL query builds SQL text from a runtime value" + suffix + ". Use `?` placeholders with a values array; choose identifiers from a fixed allowlist."
	case "sequelize-dynamic-query-text":
		return "This Sequelize query builds SQL text from a runtime value" + suffix + ". Use `replacements` or `bind` instead of interpolation."
	case "drizzle-sql-raw-dynamic":
		return "`sql.raw` inserts this runtime value" + suffix + " into the query unescaped. Use the `sql` template tag for values and `sql.identifier()` with an allowlist for names."
	}
	return libraryMessages[ruleID](suffix)
}

// Bounded fill can leave original entries in the joined text, even with a fixed replacement.
func partialFillTrace(part *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	value := skipOuterExpressions(part)
	list := value
	if ast.IsCallExpression(value) && injection.MethodName(value) == "join" {
		list = injection.ReceiverOf(value)
	}
	fill := skipOuterExpressions(list)
	if fill == nil || !ast.IsCallExpression(fill) || injection.MethodName(fill) != "fill" || len(tsx.Arguments(fill)) < 2 {
		return nil
	}
	input := injection.ReceiverOf(fill)
	if input != nil && injection.IsBuiltInArrayReceiver(fill, placeholderContextOf(context)) {
		return context.Taint.Trace(input, model.SinkKindSQL, nil)
	}
	return nil
}

// placeholderContextOf is the `Pick<RuleContext, 'checker'> & { libraryCall }` the injection helpers take.
func placeholderContextOf(context *model.SecurityRuleContext) injection.PlaceholderContext {
	return injection.PlaceholderContext{Checker: context.Checker, LibraryCall: context.LibraryCall}
}

// A Knex instance: built by the `knex(...)` factory, a property typed `Knex`, or an untyped `<base>.knex`.
func isKnexInstance(receiver *ast.Node, context *model.SecurityRuleContext) bool {
	if injection.CreatedBy(receiver, func(created *ast.Node) bool { return isKnexFactory(created, context) }, context.Checker, 0) {
		return true
	}
	declared := securitybindings.DeclaredPropertyTypeImport(receiver, context.Checker)
	return bindingMatches(declared, "knex", "Knex") || isUntypedKnexMember(receiver, context)
}

// What a Knex builder expression is known to carry. `arguments` are the names and raw fragments its calls
// write into the SQL text; the values they bind are escaped by Knex and left out. `fromKnex` records that
// some value reaching it started at Knex; `everyValueKnex` that every value reaching it did, which is what
// makes its compiled `toSQL()` text trustworthy.
type knexBuilderEvidence struct {
	arguments      []*ast.Node
	fromKnex       bool
	everyValueKnex bool
}

// The caches of the TypeScript are module-level WeakMaps keyed by node; a node belongs to one program.
var knexEvidenceCache = rule.NewKey[map[*ast.Node]*knexBuilderEvidence]("injectionrequestforgery.knexEvidence")
var knexMutationCache = rule.NewKey[map[*ast.Node][]*ast.Node]("injectionrequestforgery.knexMutation")

// Every call chained onto a use of `declaration`, as in a standalone
// `query.where('id', id)`: Knex builders mutate in place, so such a call binds values without a
// reassignment. A `clone()` starts a separate builder, so the calls after it are not collected.
func knexMutationCalls(declaration *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	cache := knexMutationCache.InProgram(context.Program, func() map[*ast.Node][]*ast.Node { return map[*ast.Node][]*ast.Node{} })
	if cached, known := cache[declaration]; known {
		return cached
	}
	symbol := context.Checker.GetSymbolAtLocation(declaration.Name())
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	collected := []*ast.Node{}
	collectChainedCalls := func(reference *ast.Node) {
		access := tsx.Parent(reference)
		for ast.IsPropertyAccessExpression(access) && tsx.Unreparse(access.Expression()) == reference {
			call := tsx.Parent(access)
			if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access || access.Name().Text() == "clone" {
				return
			}
			collected = append(collected, call)
			reference = call
			access = tsx.Parent(call)
		}
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) &&
			node != declaration.Name() &&
			symbol != nil &&
			context.Checker.GetSymbolAtLocation(node) == symbol {
			collectChainedCalls(node)
		}
		tsx.ForEachChild(node, visit)
	}
	if scope != nil && symbol != nil {
		visit(scope)
	}
	cache[declaration] = collected
	return collected
}

// knexVariableEvidence merges the values a local builder variable takes, and is nil when none is Knex-built.
func knexVariableEvidence(declaration *ast.Node, values, collected []*ast.Node, context *model.SecurityRuleContext, resolving map[*ast.Node]bool) *knexBuilderEvidence {
	resolving[declaration] = true
	defer delete(resolving, declaration)
	alternatives := make([]*knexBuilderEvidence, 0, len(values))
	for _, value := range values {
		alternatives = append(alternatives, computeKnexBuilderEvidence(value, context, resolving))
	}
	// A value the variable takes from elsewhere does not clear the bindings a Knex-built value carries.
	built := []*knexBuilderEvidence{}
	for _, evidence := range alternatives {
		if evidence != nil {
			built = append(built, evidence)
		}
	}
	if !slices.ContainsFunc(built, func(evidence *knexBuilderEvidence) bool { return evidence.fromKnex }) {
		return nil
	}
	gathered := append([]*ast.Node{}, collected...)
	for _, evidence := range built {
		gathered = append(gathered, evidence.arguments...)
	}
	// Every call on a connection starts a separate query, so another query's text is not part of this one.
	if slices.ContainsFunc(values, func(value *ast.Node) bool { return !isKnexConnection(value, context) }) {
		for _, mutation := range knexMutationCalls(declaration, context) {
			gathered = append(gathered, knexTextArguments(mutation, context, resolving)...)
		}
	}
	everyBuiltKnex := !slices.ContainsFunc(built, func(evidence *knexBuilderEvidence) bool { return !evidence.everyValueKnex })
	return &knexBuilderEvidence{
		arguments:      gathered,
		fromKnex:       true,
		everyValueKnex: len(built) == len(alternatives) && everyBuiltKnex,
	}
}

// The builder a Knex chain (`db('t').where('id', id)`) builds, following a local builder variable
// through its initializer, reassignments and in-place calls; nil when no value reaching it
// starts at Knex. `resolving` holds the variables being resolved: a write such as
// `query = query.where(...)` extends that same builder, so it is not resolved again.
func computeKnexBuilderEvidence(expression *ast.Node, context *model.SecurityRuleContext, resolving map[*ast.Node]bool) *knexBuilderEvidence {
	returnedBuilder := projectReturnedBuilder(expression, context, resolving)
	if returnedBuilder != nil {
		return returnedBuilder
	}
	collected := []*ast.Node{}
	node := skipOuterExpressions(expression)
	isKnex := false
	for ast.IsCallExpression(node) || ast.IsPropertyAccessExpression(node) {
		if ast.IsCallExpression(node) {
			if !isKnexConnection(node, context) {
				collected = append(collected, knexTextArguments(node, context, resolving)...)
			}
			isKnex = isKnex || libraryModule(context.LibraryCall(node)) == "knex"
		} else {
			isKnex = isKnex || isKnexInstance(node, context)
		}
		node = skipOuterExpressions(node.Expression())
	}
	var declaration *ast.Node
	if ast.IsIdentifier(node) {
		if symbol := context.Checker.GetSymbolAtLocation(node); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
	}
	if declaration != nil && resolving[declaration] {
		return &knexBuilderEvidence{arguments: collected, fromKnex: isKnex, everyValueKnex: true}
	}
	// A local builder variable is followed first: its initializer holds the bindings, and a typed
	// builder variable would otherwise already count as a Knex instance with none.
	var values []*ast.Node
	hasValues := false
	if ast.IsIdentifier(node) && len(resolving) < injection.MaxVariableDepth {
		values, hasValues = injection.LocalValues(node, context.Checker)
	}
	if hasValues && declaration != nil && ast.IsVariableDeclaration(declaration) {
		if merged := knexVariableEvidence(declaration, values, collected, context, resolving); merged != nil {
			return merged
		}
	}
	if isKnex || isKnexInstance(node, context) || isAnnotatedKnexBuilder(node, context) {
		return &knexBuilderEvidence{arguments: collected, fromKnex: true, everyValueKnex: true}
	}
	return nil
}

// A parameter or variable annotated `Knex.QueryBuilder` with `Knex` imported from `knex`: the
// annotation names the builder even when the package types are not installed. An initializer or a
// write can still put any value behind the annotation (`= {...} as any`), so only a binding that
// takes its value from its caller, unchanged, is trusted.
func isAnnotatedKnexBuilder(node *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsIdentifier(node) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !(ast.IsParameterDeclaration(declaration) || ast.IsVariableDeclaration(declaration)) {
		return false
	}
	if declaration.Initializer() != nil || !ast.IsIdentifier(declaration.Name()) || isWritten(declaration, context) {
		return false
	}
	declaredType := tsx.DeclaredType(declaration)
	if declaredType == nil || !ast.IsTypeReferenceNode(declaredType) || !ast.IsQualifiedName(declaredType.AsTypeReferenceNode().TypeName) {
		return false
	}
	qualified := declaredType.AsTypeReferenceNode().TypeName.AsQualifiedName()
	namespace := securitybindings.ImportedFrom(qualified.Left, context.Checker)
	return bindingMatches(namespace, "knex", "Knex") && qualified.Right.Text() == "QueryBuilder"
}

// Whether any assignment, destructuring or update in the binding's scope writes to it.
func isWritten(declaration *ast.Node, context *model.SecurityRuleContext) bool {
	symbol := context.Checker.GetSymbolAtLocation(declaration.Name())
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	if symbol == nil || scope == nil {
		return true
	}
	var writes func(node *ast.Node) bool
	writes = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && ast.IsAssignmentTarget(node) && context.Checker.GetSymbolAtLocation(node) == symbol {
			return true
		}
		return tsx.ForEachChildUntil(node, writes)
	}
	return writes(scope)
}

// `applyFilter(knex, query).query`: a project function every return of which hands back a Knex
// builder in that property, as a filter helper returning `{ query: rootQuery }` does.
func projectReturnedBuilder(expression *ast.Node, context *model.SecurityRuleContext, resolving map[*ast.Node]bool) *knexBuilderEvidence {
	member := skipOuterExpressions(expression)
	if !ast.IsPropertyAccessExpression(member) {
		return nil
	}
	call := skipOuterExpressions(member.Expression())
	var fn *ast.Node
	if ast.IsCallExpression(call) {
		fn = projectFunctionBody(call.Expression(), context)
	}
	if fn == nil || resolving[fn] || len(resolving) >= injection.MaxVariableDepth {
		return nil
	}
	returned := returnedExpressions(fn)
	builders := make([]*ast.Node, 0, len(returned))
	for _, value := range returned {
		builders = append(builders, returnedProperty(value, member.Name().Text()))
	}
	if len(builders) == 0 {
		return nil
	}
	for _, builder := range builders {
		if builder == nil {
			return nil
		}
	}
	resolving[fn] = true
	evidence := make([]*knexBuilderEvidence, 0, len(builders))
	for _, builder := range builders {
		evidence = append(evidence, computeKnexBuilderEvidence(builder, context, resolving))
	}
	delete(resolving, fn)
	for _, entry := range evidence {
		if entry == nil || !entry.fromKnex || !entry.everyValueKnex {
			return nil
		}
	}
	gathered := []*ast.Node{}
	for _, entry := range evidence {
		gathered = append(gathered, entry.arguments...)
	}
	return &knexBuilderEvidence{arguments: gathered, fromKnex: true, everyValueKnex: true}
}

// The block body of the project function a callee names, followed through an import.
func projectFunctionBody(callee *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	name := skipOuterExpressions(callee)
	if !ast.IsIdentifier(name) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(name)
	if symbol != nil && coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
		symbol = context.Checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if !ast.IsFunctionDeclaration(declaration) {
		return nil
	}
	if bodyData := declaration.BodyData(); bodyData != nil && bodyData.AsteriskToken != nil {
		return nil
	}
	return declaration.Body()
}

// The values a function body returns, skipping the returns of functions nested inside it. A bare
// `return;` is nil.
func returnedExpressions(body *ast.Node) []*ast.Node {
	values := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) || ast.IsClassLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			values = append(values, tsx.Unreparse(node.Expression()))
		}
		tsx.ForEachChild(node, visit)
	}
	tsx.ForEachChild(body, visit)
	return values
}

// `query` in `return { query: rootQuery, hasJoins }`; nil for any other returned shape, including
// a literal whose spread or dynamic key could supply another `query`. A second static key such as
// `['query']` or `'query'` makes the match ambiguous.
func returnedProperty(returned *ast.Node, name string) *ast.Node {
	value := skipOuterExpressions(returned)
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	properties := value.Properties()
	for _, property := range properties {
		if ast.IsSpreadAssignment(property) {
			return nil
		}
		propertyName := property.Name()
		if propertyName != nil && ast.IsComputedPropertyName(propertyName) {
			if _, known := coresyntaxast.StaticPropertyName(propertyName, nil); !known {
				return nil
			}
		}
	}
	matches := []*ast.Node{}
	for _, property := range properties {
		propertyName := property.Name()
		if propertyName == nil {
			continue
		}
		if text, known := coresyntaxast.StaticPropertyName(propertyName, nil); known && text == name {
			matches = append(matches, property)
		}
	}
	if len(matches) == 1 && ast.IsPropertyAssignment(matches[0]) {
		return tsx.Unreparse(matches[0].Initializer())
	}
	return nil
}

// The evidence for one builder expression, computed once: the tracer and the contextual reason both
// ask for the same builder.
func knexBuilder(expression *ast.Node, context *model.SecurityRuleContext) *knexBuilderEvidence {
	cache := knexEvidenceCache.InProgram(context.Program, func() map[*ast.Node]*knexBuilderEvidence { return map[*ast.Node]*knexBuilderEvidence{} })
	if known, cached := cache[expression]; cached {
		return known
	}
	evidence := computeKnexBuilderEvidence(expression, context, map[*ast.Node]bool{})
	var result *knexBuilderEvidence
	if evidence != nil {
		unique := []*ast.Node{}
		seen := map[*ast.Node]bool{}
		for _, argument := range evidence.arguments {
			if !seen[argument] {
				seen[argument] = true
				unique = append(unique, argument)
			}
		}
		result = &knexBuilderEvidence{arguments: unique, fromKnex: evidence.fromKnex, everyValueKnex: evidence.everyValueKnex}
	}
	cache[expression] = result
	return result
}

// `builder.toQuery()` and `builder.toString()` write the builder's query as SQL text, read directly or
// through a const. Knex escapes the values it binds, but not the raw fragments the builder was given.
// inlinedBuilder is nil when the part is not such a call on a Knex builder.
func inlinedBuilder(part *ast.Node, context *model.SecurityRuleContext) *knexBuilderEvidence {
	value := skipOuterExpressions(part)
	if ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, context.Checker)
		if initializer == nil {
			return nil
		}
		value = skipOuterExpressions(initializer)
	}
	if !ast.IsCallExpression(value) || len(tsx.Arguments(value)) > 0 {
		return nil
	}
	method := injection.MethodName(value)
	if method != "toQuery" && method != "toString" {
		return nil
	}
	builder := injection.ReceiverOf(value)
	if builder == nil {
		return nil
	}
	return knexBuilder(builder, context)
}

// `builder.toSQL()` on a Knex builder, the call that compiles it into placeholder text, read directly
// or through a `const compiled = builder.toSQL()` binding. Every value that can reach the builder must
// start at Knex: a single foreign value could supply its own `toSQL()`.
func compiledKnexBuilder(node *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	value := skipOuterExpressions(node)
	if value != nil && ast.IsIdentifier(value) && depth < injection.MaxVariableDepth {
		symbol := context.Checker.GetSymbolAtLocation(value)
		if symbol == nil || symbol.ValueDeclaration == nil {
			return false
		}
		declaration := symbol.ValueDeclaration
		isStable := ast.IsVariableDeclaration(declaration) && coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst)
		return isStable && compiledKnexBuilder(declaration.Initializer(), context, depth+1)
	}
	if value == nil || !ast.IsCallExpression(value) || len(tsx.Arguments(value)) > 0 || injection.MethodName(value) != "toSQL" {
		return false
	}
	builder := injection.ReceiverOf(value)
	if builder == nil {
		return false
	}
	evidence := knexBuilder(builder, context)
	return evidence != nil && evidence.everyValueKnex
}

// `const { sql } = builder.toSQL()` or `builder.toSQL().sql`: Knex compiles the builder into text with
// `?` placeholders and returns the bound values separately, so the text itself holds no request value.
func isCompiledBuilderSql(part *ast.Node, context *model.SecurityRuleContext) bool {
	value := skipOuterExpressions(part)
	if ast.IsPropertyAccessExpression(value) {
		return value.Name().Text() == "sql" && compiledKnexBuilder(value.Expression(), context, 0)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(value)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsBindingElement(declaration) || !ast.IsObjectBindingPattern(tsx.Parent(declaration)) {
		return false
	}
	key := declaration.PropertyNameOrName()
	variable := tsx.Parent(tsx.Parent(declaration))
	return ast.IsIdentifier(key) &&
		key.Text() == "sql" &&
		ast.IsVariableDeclaration(variable) &&
		coresyntaxast.HasBitFlag(variable.Parent.Flags, ast.NodeFlagsConst) &&
		compiledKnexBuilder(variable.Initializer(), context, 0)
}

func builderTextTrace(builder *knexBuilderEvidence, context *model.SecurityRuleContext) *model.Trace {
	for _, argument := range builder.arguments {
		if ast.IsSpreadElement(argument) {
			continue
		}
		trace := context.Taint.Trace(argument, model.SinkKindSQL, nil)
		if trace != nil {
			return trace
		}
	}
	return nil
}

func partTrace(part *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	builder := inlinedBuilder(part, context)
	if builder != nil {
		if trace := builderTextTrace(builder, context); trace != nil {
			return trace
		}
		// Tracing the whole part would follow the values Knex escapes, which are safe unless the query stands
		// inside a quoted string.
		if isInsideQuotedText(part, context.Checker) {
			if trace := chainArgumentTrace(part, context); trace != nil {
				return trace
			}
		} else if builder.everyValueKnex {
			return nil
		}
	}
	if trace := context.Taint.Trace(part, model.SinkKindSQL, nil); trace != nil {
		return trace
	}
	return partialFillTrace(part, context)
}

// dynamicTextResult is `{ trace, inlinesBindings? }`: trace is nil when no part reaches the request.
type dynamicTextResult struct {
	trace           *model.Trace
	inlinesBindings bool
}

// dynamicText returns the result when the SQL text argument is dynamic (trace nil when no part reaches the
// request), else nil. `inlinesBindings` marks untraced text that holds a Knex builder's
// own names and fragments, which the reviewer should check rather than the literal fragments.
func dynamicText(argument *ast.Node, call *ast.Node, context *model.SecurityRuleContext) *dynamicTextResult {
	assembledParts, assembled := injection.UnresolvedParts(argument, call, placeholderContextOf(context), 0)
	if !assembled {
		if isCompiledBuilderSql(argument, context) || KnexFillsEveryValue(argument, call, context) {
			return nil
		}
		if trace := partTrace(argument, context); trace != nil {
			return &dynamicTextResult{trace: trace}
		}
		if inlinedBuilder(argument, context) != nil {
			return &dynamicTextResult{inlinesBindings: true}
		}
		return nil
	}
	parts := []*ast.Node{}
	for _, part := range assembledParts {
		if !isCompiledBuilderSql(part, context) && !KnexFillsEveryValue(part, call, context) {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	for _, part := range parts {
		if trace := partTrace(part, context); trace != nil {
			return &dynamicTextResult{trace: trace}
		}
	}
	inlinesBindings := false
	for _, part := range parts {
		if inlinedBuilder(part, context) != nil {
			inlinesBindings = true
			break
		}
	}
	return &dynamicTextResult{inlinesBindings: inlinesBindings}
}

func checkText(argument *ast.Node, call *ast.Node, ruleID string, context *model.SecurityRuleContext) {
	checkTarget(SqlTextTarget{RuleID: ruleID, Text: argument}, call, context)
}

func checkTarget(target SqlTextTarget, call *ast.Node, context *model.SecurityRuleContext) {
	argument := target.Text
	if argument == nil || ast.IsSpreadElement(argument) {
		return
	}
	isProven := !target.IsName && DirectRequestText(argument, call, context, DirectRead{RouteParams: true})
	if !isProven && context.Scan.ProofOnly(target.RuleID) {
		return
	}
	dynamic := dynamicText(argument, call, context)
	if dynamic == nil || (target.TracedOnly && dynamic.trace == nil) {
		return
	}
	var reason *string
	if dynamic.trace == nil {
		chosen := untracedReason
		if dynamic.inlinesBindings {
			chosen = inlinedBindingsReason
		}
		reason = &chosen
	}
	message := messageOf(target.RuleID, injection.SourceSuffix(dynamic.trace))
	if reason != nil || !isProven {
		injection.ReportTraced(context, model.TracedReport{Node: argument, RuleID: target.RuleID, Message: message, Trace: dynamic.trace, ContextualReason: reason})
		return
	}
	details := rule.NewObject().Set("taint", dynamic.trace).Set("confidence", "confirmed").Set("confidenceReason", evidence.RequestTextInSQL)
	contextual, _ := secmisc.HopReason(*dynamic.trace)
	context.Report(argument, target.RuleID, message, contextual, details)
}

func prismaText(call *ast.Node, method string) *ast.Node {
	if prismaUnsafeMethods[method] {
		return astkit.RawArgument(call, 0)
	}
	receiver := skipOuterExpressions(injection.ReceiverOf(call))
	if method == "raw" && receiver != nil && ast.IsIdentifier(receiver) && receiver.Text() == "Prisma" {
		return astkit.RawArgument(call, 0)
	}
	return nil
}

// Other ORMs (Strapi, MikroORM) also name a method `createQueryBuilder`: the call must resolve to
// TypeORM, or, when its receiver's type is unknown, the file must import TypeORM.
func isTypeormBuilderCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	library := context.LibraryCall(call)
	if module := libraryModule(library); module != "" {
		return module == "typeorm"
	}
	for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(call).AsNode()) {
		if ast.IsImportDeclaration(statement) {
			specifier := statement.AsImportDeclaration().ModuleSpecifier
			if ast.IsStringLiteral(specifier) && specifier.Text() == "typeorm" {
				return true
			}
		}
	}
	return false
}

// The builder comes from TypeORM's `createQueryBuilder(...)` in the same chain, or through a local
// `const qb = ...`.
func isQueryBuilderChain(expression *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	node := skipOuterExpressions(expression)
	for node != nil && (ast.IsCallExpression(node) || ast.IsPropertyAccessExpression(node)) {
		if ast.IsCallExpression(node) && injection.MethodName(node) == "createQueryBuilder" {
			return isTypeormBuilderCall(node, context)
		}
		node = skipOuterExpressions(node.Expression())
	}
	if node == nil || !ast.IsIdentifier(node) || depth >= injection.MaxVariableDepth {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	return ast.IsVariableDeclaration(declaration) &&
		declaration.Initializer() != nil &&
		isQueryBuilderChain(declaration.Initializer(), context, depth+1)
}

// typeormTexts: the entries are nil where the TypeScript reads undefined (a missing argument).
func typeormTexts(call *ast.Node, method string, library *model.LibraryCall, context *model.SecurityRuleContext) []*ast.Node {
	if method == "query" && libraryModule(library) == "typeorm" {
		return []*ast.Node{astkit.RawArgument(call, 0)}
	}
	isBuilder := typeormBuilderMethods[method]
	if !isBuilder && !typeormJoinMethods[method] {
		return []*ast.Node{}
	}
	receiver := injection.ReceiverOf(call)
	fromBuilder := (libraryModule(library) == "typeorm" && strings.HasSuffix(libraryExported(library), "QueryBuilder")) ||
		(receiver != nil && isQueryBuilderChain(receiver, context, 0))
	if !fromBuilder {
		return []*ast.Node{}
	}
	if !isBuilder {
		return []*ast.Node{astkit.RawArgument(call, 0), astkit.RawArgument(call, 2)}
	}
	first := astkit.RawArgument(call, 0)
	firstNode := skipOuterExpressions(first)
	if firstNode != nil && ast.IsArrayLiteralExpression(firstNode) {
		return append([]*ast.Node{}, firstNode.Elements()...)
	}
	return []*ast.Node{first}
}

func isKnexFactory(created *ast.Node, context *model.SecurityRuleContext) bool {
	return ast.IsCallExpression(created) && libraryModule(context.LibraryCall(created)) == "knex"
}

// The native compiler does not carry a statement's JSDoc into `(target = function)`, so a `@param` tag on such a
// function cannot be ruled out there; both engines treat its parameters as annotated.
func isParenthesizedAssignmentValue(fn *ast.Node) bool {
	assignment := tsx.Parent(fn)
	return ast.IsBinaryExpression(assignment) &&
		assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		assignment.AsBinaryExpression().Right == fn &&
		ast.IsParenthesizedExpression(tsx.Parent(assignment))
}

// A destructured binding takes its type from the annotation on the enclosing parameter or variable.
func isAnnotated(declaration *ast.Node) bool {
	owner := declaration
	for ast.IsBindingElement(owner) || ast.IsObjectBindingPattern(owner) || ast.IsArrayBindingPattern(owner) {
		owner = tsx.Parent(owner)
	}
	// An assignment declaration such as `this.db = db` carries its JSDoc on the enclosing statement, where these
	// checks cannot see it; treat it as annotated so an explicit tag is never reported.
	if !ast.IsParameterDeclaration(owner) && !ast.IsVariableDeclaration(owner) && !ast.IsPropertyDeclaration(owner) {
		return true
	}
	if ast.IsParameterDeclaration(owner) && isParenthesizedAssignmentValue(tsx.Parent(owner)) {
		return true
	}
	// In JavaScript the annotation is a JSDoc `@type` or `@param {T}` tag. TypeScript's `owner.type` never holds it but
	// `getJSDocType` finds it; typescript-go synthesizes the type from the tag, so `Type()` covers both.
	return owner.Type() != nil
}

// skipParenthesesWithoutJSDoc is `ts.skipParentheses(node, true)`: a parenthesized JSDoc type assertion stays. A JSDoc
// `@satisfies` tag types nothing, and TypeScript has only parentheses there.
func skipParenthesesWithoutJSDoc(node *ast.Node) *ast.Node {
	for node != nil && (ast.IsParenthesizedExpression(node) && !ast.IsJSDocTypeAssertion(node) ||
		ast.IsSatisfiesExpression(node) && tsx.IsReparsedCast(node)) {
		node = node.Expression()
	}
	return node
}

// `<base>.knex.raw(...)` where nothing types `<base>`: an untyped (implicit `any`) dependency such as
// a destructured plain-JS constructor parameter. An explicit annotation, even `any`, keeps it quiet.
func isUntypedKnexMember(receiver *ast.Node, context *model.SecurityRuleContext) bool {
	// Only parentheses are peeled: an assertion or `!` on the receiver types it explicitly.
	member := skipParenthesesWithoutJSDoc(receiver)
	if member == nil || !ast.IsPropertyAccessExpression(member) || ast.IsOptionalChain(member) || member.Name().Text() != "knex" {
		return false
	}
	// Only parentheses are peeled: a type assertion on the base types it explicitly.
	base := skipParenthesesWithoutJSDoc(member.Expression())
	if context.Checker.GetTypeAtLocation(base).Flags()&checker.TypeFlagsAny == 0 {
		return false
	}
	if !ast.IsIdentifier(base) && !ast.IsPropertyAccessExpression(base) {
		return false // no symbol: its annotation cannot be checked
	}
	baseName := base
	if ast.IsPropertyAccessExpression(base) {
		baseName = base.Name()
	}
	symbol := context.Checker.GetSymbolAtLocation(baseName)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if isAnnotated(declaration) {
			return false
		}
	}
	return true
}

func knexText(call *ast.Node, method string, library *model.LibraryCall, context *model.SecurityRuleContext) *ast.Node {
	if knexRawMethods[method] {
		return astkit.RawArgument(call, 0)
	}
	if method != "raw" {
		return nil
	}
	receiver := injection.ReceiverOf(call)
	if libraryModule(library) == "knex" || injection.CreatedBy(receiver, func(created *ast.Node) bool { return isKnexFactory(created, context) }, context.Checker, 0) {
		return astkit.RawArgument(call, 0)
	}
	if libraryModule(library) != "" {
		return nil
	}
	declared := securitybindings.DeclaredPropertyTypeImport(receiver, context.Checker)
	if bindingMatches(declared, "knex", "Knex") {
		return astkit.RawArgument(call, 0)
	}
	if isUntypedKnexMember(receiver, context) {
		return astkit.RawArgument(call, 0)
	}
	return nil
}

func mysqlText(call *ast.Node, method string, library *model.LibraryCall, context *model.SecurityRuleContext) *ast.Node {
	if method != "query" && method != "execute" {
		return nil
	}
	recognised := injection.IsMysqlModule(libraryModule(library)) ||
		injection.CreatedBy(injection.ReceiverOf(call), func(created *ast.Node) bool {
			return injection.IsMysqlFactory(created, context.LibraryCall)
		}, context.Checker, 0)
	if recognised {
		return astkit.RawArgument(call, 0)
	}
	return nil
}

func sequelizeText(call *ast.Node, method string, library *model.LibraryCall, context *model.SecurityRuleContext) *ast.Node {
	if method == "query" && injection.IsSequelizeInstance(injection.ReceiverOf(call), library, placeholderContextOf(context)) {
		return astkit.RawArgument(call, 0)
	}
	if injection.CalledExport(library) == "literal" && injection.HasModule(injection.SequelizeModules, libraryModule(library)) {
		return astkit.RawArgument(call, 0)
	}
	var receiver *ast.Node
	if method == "literal" {
		receiver = skipOuterExpressions(injection.ReceiverOf(call))
	}
	// /^[sS]equelize$/
	if receiver != nil && ast.IsIdentifier(receiver) && (receiver.Text() == "sequelize" || receiver.Text() == "Sequelize") {
		return astkit.RawArgument(call, 0)
	}
	return nil
}

func drizzleText(call *ast.Node, method string, library *model.LibraryCall) *ast.Node {
	if method == "raw" && libraryExported(library) == "sql" && strings.HasPrefix(libraryModule(library), "drizzle-orm") {
		return astkit.RawArgument(call, 0)
	}
	return nil
}

var sqlTextRules = []string{
	"drizzle-sql-raw-dynamic", "knex-raw-dynamic-text", "kysely-sql-raw-dynamic", "mikro-orm-dynamic-query-text",
	"mysql-dynamic-query-text", "pg-dynamic-query-text", "prisma-raw-unsafe-dynamic", "sequelize-dynamic-query-text",
	"sqlite-dynamic-query-text", "typeorm-dynamic-query-text",
}

// passesRequestText: an argument of the call, or an entry of a list of texts, is built from a request value. A default
// scan asks this first, since it is cheaper than finding the library of every `get` and `where`.
func passesRequestText(call *ast.Node, context *model.SecurityRuleContext) bool {
	isRequestText := func(text *ast.Node) bool {
		return DirectRequestText(text, call, context, DirectRead{RouteParams: true})
	}
	return slices.ContainsFunc(tsx.Arguments(call), func(argument *ast.Node) bool {
		node := strip(argument)
		return isRequestText(node) || (ast.IsArrayLiteralExpression(node) && slices.ContainsFunc(node.Elements(), isRequestText))
	})
}

func check(call *ast.Node, context *model.SecurityRuleContext) {
	if len(tsx.Arguments(call)) == 0 {
		return
	}
	method := injection.MethodName(call)
	if method != "" && !allSqlMethods[method] {
		return
	}
	showsUnproven := func(ruleID string) bool { return !context.Scan.ProofOnly(ruleID) }
	if !slices.ContainsFunc(sqlTextRules, showsUnproven) && !passesRequestText(call, context) {
		return
	}
	library := context.LibraryCall(call)
	var prisma *ast.Node
	if method != "" {
		prisma = prismaText(call, method)
	}
	if prisma != nil {
		checkText(prisma, call, "prisma-raw-unsafe-dynamic", context)
		return
	}
	if method == "" && injection.CalledExport(library) == "literal" && injection.HasModule(injection.SequelizeModules, libraryModule(library)) {
		checkText(astkit.RawArgument(call, 0), call, "sequelize-dynamic-query-text", context)
		return
	}
	targets := libraryTextTargets(call, method, library, context)
	if len(targets) > 0 {
		for _, target := range targets {
			checkTarget(target, call, context)
		}
		return
	}
	if method == "" {
		return
	}
	if drizzle := drizzleText(call, method, library); drizzle != nil {
		checkText(drizzle, call, "drizzle-sql-raw-dynamic", context)
		return
	}
	if knex := knexText(call, method, library, context); knex != nil {
		checkText(knex, call, "knex-raw-dynamic-text", context)
		return
	}
	if typeorm := typeormTexts(call, method, library, context); len(typeorm) > 0 {
		for index, text := range typeorm {
			// A join's first text names a relation or table of the schema.
			isName := index == 0 && typeormJoinMethods[method]
			checkTarget(SqlTextTarget{RuleID: "typeorm-dynamic-query-text", Text: text, IsName: isName}, call, context)
		}
		return
	}
	if mysql := mysqlText(call, method, library, context); mysql != nil {
		checkText(mysql, call, "mysql-dynamic-query-text", context)
		return
	}
	if sequelize := sequelizeText(call, method, library, context); sequelize != nil {
		checkText(sequelize, call, "sequelize-dynamic-query-text", context)
	}
}
