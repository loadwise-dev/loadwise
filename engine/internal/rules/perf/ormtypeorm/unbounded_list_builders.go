// Port of lib/performance/orm/unbounded-list-builders.ts.
// Without a schema a filter on a unique column cannot be told apart from a list
// filter, so these findings are contextual.
package ormtypeorm

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverssql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// BuilderListQuery is BuilderListQuery: a list query with no row limit, shaped like the list queries of
// unbounded-list-queries.ts.
type BuilderListQuery struct {
	Label string
	// Top is a CallExpression.
	Top        *ast.Node
	ReportNode *ast.Node
	Reason     string
	// IdList is the id list a MongoDB `_id: { $in }` filter matches, which caps the rows at its length; nil where
	// TypeScript has undefined.
	IdList              *ast.Node
	IntersectingIdLists []*ast.Node
	AlternativeIdLists  []*ast.Node
	// Reaches is set when the rows reach the response through a binding rather than through `top` itself; nil where
	// TypeScript has undefined.
	Reaches func(handler model.RequestHandlerFunction) bool
}

// BuilderListRecogniser is BuilderListRecogniser. call is a CallExpression and access a PropertyAccessExpression; the
// result is nil where TypeScript returns undefined.
type BuilderListRecogniser func(call *ast.Node, access *ast.Node, context *rule.Context) *BuilderListQuery

// One method call of a builder chain, outermost first.
type chainStep struct {
	name         string
	call, access *ast.Node
}

const NO_SCHEMA_REASON = "This query builder or driver carries no schema here, so a filter on a unique column (one row) or a table that is small by construction could not be ruled out."

// Steps that only filter, order, join or pick columns: the query still returns every matching row.
// Any other step (limit, first, count, groupBy, insert, a conditional `modify`) keeps the chain quiet.
var knexListSteps = []string{
	"select", "column", "columns", "from", "distinct", "where", "andWhere", "orWhere",
	"orWhereIn", "whereNot", "whereIn", "whereNotIn", "whereNull", "whereNotNull",
	"whereBetween", "whereLike", "whereILike", "whereRaw", "orderBy", "join",
	"innerJoin", "leftJoin", "leftOuterJoin", "rightJoin",
}
var objectionListSteps = append(slices.Clone(knexListSteps), "withGraphFetched", "withGraphJoined", "joinRelated")
var kyselyListSteps = []string{
	"select", "selectAll", "distinct", "where", "whereRef", "orderBy", "innerJoin", "leftJoin", "rightJoin", "fullJoin",
}

// `skip` drops the first rows and still returns all the others.
var mongodbCursorSteps = []string{
	"sort", "skip", "project", "hint", "comment", "maxTimeMS", "collation", "allowDiskUse",
}

var aggregateCall = jsre.MustCompile(`\b(?:count|countAll|countDistinct|sum|avg|min|max)\s*\(|\bfn\s*\.`, "i")

// `where('id', x)`, `where('users.id', '=', x)` and `where({ id })`: one row.
var idColumn = jsre.MustCompile(`^(?:\w+\.)?id$`, "i")
var sqlSelect = jsre.MustCompile(`^\s*select\b`, "i")
var sqlWith = jsre.MustCompile(`^\s*with\b`, "i")
var sqlLimit = jsre.MustCompile(`\blimit\b|\bfetch\s+(?:first|next)\b`, "i")

// `SELECT 1` or `SELECT now()` reads no table and returns one row.
var sqlFrom = jsre.MustCompile(`\bfrom\b`, "i")
var subqueryStart = jsre.MustCompile(`^\s*(?:select|with)\b`, "i")
var cteStart = jsre.MustCompile(`^\s*with\s+(?:recursive\s+)?`, "i")
var cteNameAs = jsre.MustCompile(`^\s*([\w$]+|"[\w$]+"|"")\s*(?:\([^()]*\)\s*)?as\s+(?:not\s+)?(?:materialized\s+)?\(`, "i")
var soleCteSource = jsre.MustCompile(`\bfrom\s+([\w$]+|"[\w$]+")(?:\s+(?:as\s+)?(?:[\w$]+|"[\w$]+"|""))?\s*(?:where\b|group\s+by\b|having\b|order\s+by\b|limit\b|fetch\b|(?:;\s*)?$)`, "i")
var soleDerivedSource = jsre.MustCompile(`\bfrom\s*\(\)(?:\s+(?:as\s+)?(?:[\w$]+|"[\w$]+"|""))?\s*(?:where\b|group\s+by\b|having\b|order\s+by\b|limit\b|fetch\b|(?:;\s*)?$)`, "i")
var sqlAggregate = jsre.MustCompile(`\b(?:count|sum|avg|min|max)\s*\(|\bgroup\s+by\b|\bdistinct\s+on\b`, "i")
var sqlPinnedRow = jsre.MustCompile(`\bwhere\s+(?:(?:[\w$]+|"[\w$]+")\.)?(?:id|"id")\s*=\s*(?:\$\d+|\?|[:@$]\w+)`, "i")
var sqlWhereClause = jsre.MustCompile(`\bwhere\b([\s\S]*?)(?=\bgroup\s+by\b|\bhaving\b|\border\s+by\b|\blimit\b|\bfetch\b|\bfor\s+(?:update|share)\b|\bunion\b|;|$)`, "i")
var sqlAndPinnedRow = jsre.MustCompile(`\band\s+(?:(?:[\w$]+|"[\w$]+")\.)?(?:id|"id")\s*=\s*(?:\$\d+|\?|[:@$]\w+)`, "i")

// An `or`, or a `not (...)` around the conjuncts, can match rows the id conjunct does not.
var sqlWidening = jsre.MustCompile(`\bor\b|\bnot\s*\(`, "i")
var sqlIdInSubquery = jsre.MustCompile(`\bwhere\s+(?:(?:[\w$]+|"[\w$]+")\.)?(?:id|"id")\s+in\s*\(`, "i")
var sqlWhereOr = jsre.MustCompilePredicate(`\bwhere\b[\s\S]*\bor\b`, `\bwhere\b(?:(?!\bwhere\b)[\s\S])*\bor\b`, "i")

// SqlDialect is SqlDialect.
type SqlDialect string

const (
	SqlDialectPostgres SqlDialect = "postgres"
	SqlDialectMysql    SqlDialect = "mysql"
	SqlDialectSqlite   SqlDialect = "sqlite"
)

func normalizeSqlIdentifier(identifier string, dialect SqlDialect) string {
	unquoted := identifier
	if strings.HasPrefix(identifier, `"`) && strings.HasSuffix(identifier, `"`) {
		unquoted = jskit.Slice(identifier, 1, -1)
	}
	if dialect == SqlDialectPostgres && strings.HasPrefix(identifier, `"`) {
		return unquoted
	}
	return jskit.ToLowerCase(unquoted)
}

// endsWithFrom is `/\bfrom\s*$/i`, read from the end: the pattern would read all the text before every parenthesis.
func endsWithFrom(text string) bool {
	trimmed := jskit.TrimEnd(text)
	start := len(trimmed) - len("from")
	return start >= 0 && strings.EqualFold(trimmed[start:], "from") && (start == 0 || !isASCIIWordByte(trimmed[start-1]))
}

func isASCIIWordByte(character byte) bool {
	return character == '_' || character >= '0' && character <= '9' || character >= 'a' && character <= 'z' ||
		character >= 'A' && character <= 'Z'
}

// A subquery's row bound is relevant only when it is the outer SELECT's sole source.
func withoutInnerQueries(sql string, preserveDerivedSource bool) string {
	depth, hiddenAt := 0, 0
	var output strings.Builder
	input := jsre.NewInput(sql)
	for index, character := range sql {
		switch character {
		case '(':
			depth++
			preserved := preserveDerivedSource && depth == 1 && endsWithFrom(output.String())
			if hiddenAt == 0 && !preserved && subqueryStart.ExecTail(input, index+1) != nil {
				hiddenAt = depth
				output.WriteString("()")
			}
		case ')':
			closesInnerQuery := hiddenAt == depth
			depth--
			if closesInnerQuery {
				hiddenAt = 0
				continue
			}
		}
		if hiddenAt == 0 {
			output.WriteRune(character)
		}
	}
	return output.String()
}

// Positions stay in bytes to slice the same SQL string as jsre's matches.
func balancedParenEnd(sql string, openIndex int) (int, bool) {
	depth := 0
	for index := openIndex; index < len(sql); index++ {
		switch sql[index] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return index + 1, true
			}
		}
	}
	return 0, false
}

type cteDefinition struct {
	body string
}

type cteMap = jskit.Map[string, *cteDefinition]

func extractCtes(code string, dialect SqlDialect) (*cteMap, string, bool) {
	startMatch := cteStart.Exec(code)
	if startMatch == nil {
		return nil, "", false
	}
	cursor := startMatch.End()
	ctes := jskit.NewMap[string, *cteDefinition]()
	duplicate := false
	input := jsre.NewInput(code)
	for {
		nameMatch := cteNameAs.ExecTail(input, cursor)
		if nameMatch == nil {
			return nil, "", false
		}
		openParen := cursor + nameMatch.End() - 1
		closeParen, balanced := balancedParenEnd(code, openParen)
		if !balanced {
			return nil, "", false
		}
		name := normalizeSqlIdentifier(nameMatch.Groups[1], dialect)
		if ctes.Has(name) {
			duplicate = true
		}
		ctes.Set(name, &cteDefinition{body: code[openParen+1 : closeParen-1]})
		cursor = len(code) - len(jskit.TrimStart(code[closeParen:]))
		if cursor == len(code) || code[cursor] != ',' {
			break
		}
		cursor++
	}
	return ctes, jskit.Trim(code[cursor:]), !duplicate
}

const sqlWorkBudget = 256

type sqlAnalysisState struct {
	dialect   SqlDialect
	visited   map[*cteDefinition]bool
	memo      map[*cteMap]map[string]bool
	remaining int
}

func resolveCtesAndMain(code string, outerCtes *cteMap, dialect SqlDialect) (*cteMap, string, bool) {
	if !sqlWith.Test(code) {
		return outerCtes, code, true
	}
	parsed, main, ok := extractCtes(code, dialect)
	if parsed == nil {
		main, ok = ormresolverssql.MainStatement(code, true)
		return outerCtes, main, ok
	}
	if outerCtes.Len() == 0 {
		return parsed, main, ok
	}
	ctes := jskit.NewMap[string, *cteDefinition]()
	outerCtes.Each(ctes.Set)
	parsed.Each(ctes.Set)
	return ctes, main, ok
}

func isBoundedByIdSubquery(main, outer string, ctes *cteMap, state *sqlAnalysisState) bool {
	if sqlWhereOr.Test(outer) {
		return false
	}
	idInMatch := sqlIdInSubquery.Exec(main)
	if idInMatch == nil {
		return false
	}
	openParen := idInMatch.End() - 1
	closeParen, balanced := balancedParenEnd(main, openParen)
	return balanced && !isUnboundedSql(main[openParen+1:closeParen-1], ctes, state)
}

func isBoundedBySoleCte(outer string, ctes *cteMap, state *sqlAnalysisState) bool {
	match := soleCteSource.Exec(outer)
	if match == nil {
		return false
	}
	cteName := normalizeSqlIdentifier(match.Groups[1], state.dialect)
	cteDef, found := ctes.Get(cteName)
	if cteName == "" || !found || state.visited[cteDef] {
		return false
	}
	ctesMemo := state.memo[ctes]
	unbounded, cached := ctesMemo[cteName]
	if !cached {
		state.visited[cteDef] = true
		unbounded = isUnboundedSql(cteDef.body, ctes, state)
		delete(state.visited, cteDef)
		if ctesMemo == nil {
			ctesMemo = make(map[string]bool)
			state.memo[ctes] = ctesMemo
		}
		ctesMemo[cteName] = unbounded
	}
	return !unbounded
}

// `where org_id = $1 and id = $2`: a tenant-scoped primary-key lookup returns one row.
func pinsRowInConjunction(scope string) bool {
	match := sqlWhereClause.Exec(scope)
	return match != nil && !sqlWidening.Test(match.Groups[1]) && sqlAndPinnedRow.Test(match.Groups[1])
}

func isUnboundedSql(code string, outerCtes *cteMap, state *sqlAnalysisState) bool {
	if state.remaining <= 0 {
		return false
	}
	state.remaining--
	ctes, main, ok := resolveCtesAndMain(code, outerCtes, state.dialect)
	if !ok || !sqlSelect.Test(main) {
		return false
	}
	outer := withoutInnerQueries(main, false)
	if !sqlFrom.Test(outer) {
		return false
	}
	boundScope := outer
	if soleDerivedSource.Test(outer) {
		boundScope = withoutInnerQueries(main, true)
	}
	if sqlLimit.Test(boundScope) || sqlAggregate.Test(boundScope) || sqlPinnedRow.Test(boundScope) {
		return false
	}
	if pinsRowInConjunction(boundScope) || isBoundedByIdSubquery(main, outer, ctes, state) {
		return false
	}
	return !isBoundedBySoleCte(outer, ctes, state)
}

// IsUnboundedSelect checks a SELECT, or a `WITH ... SELECT`, for a limit, aggregate or `where id = ?`.
// Comments and quoted text are dropped first. A limit or aggregate inside an unused CTE body does
// not bound the outer query, while a sole referenced CTE preserves its bound.
func IsUnboundedSelect(text string, dialect SqlDialect) bool {
	if dialect == "" {
		dialect = SqlDialectPostgres
	}
	return isUnboundedSql(ormresolverssql.SqlCodeWithIdentifiers(text, dialect == SqlDialectMysql),
		jskit.NewMap[string, *cteDefinition](), &sqlAnalysisState{
			dialect:   dialect,
			visited:   make(map[*cteDefinition]bool),
			memo:      make(map[*cteMap]map[string]bool),
			remaining: sqlWorkBudget,
		})
}

// The call is the last one of its chain, so its result is what the code awaits or returns.
func isChainTop(call *ast.Node) bool {
	parent := tsx.Parent(call)
	return !(ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == call)
}

// `const q = knex('users').where(...)`: a thenable builder kept in a binding can still get
// `q.limit(20)` before it runs, so it is not judged.
func isHeldBuilder(call *ast.Node) bool {
	parent := tsx.Parent(skipOuterExpressions(call))
	if ast.IsVariableDeclaration(parent) {
		return parent.Initializer() != nil
	}
	return ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken
}

func builderChain(top *ast.Node) ([]chainStep, *ast.Node) {
	var steps []chainStep
	current := top
	for ast.IsCallExpression(current) {
		access := tsx.Unreparse(current.Expression())
		if !ast.IsPropertyAccessExpression(access) {
			break
		}
		steps = append(steps, chainStep{name: access.Name().Text(), call: current, access: access})
		current = sharedmisc.UnwrapExpression(access.Expression())
	}
	return steps, current
}

func isIdColumn(argument *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(argument)
	return value != nil && ast.IsStringLiteralLike(value) && idColumn.Test(value.Text())
}

func builderIdList(step chainStep) *ast.Node {
	if !isIdColumn(astkit.Argument(step.call, 0)) {
		return nil
	}
	operator := astkit.Argument(step.call, 1)
	if step.name == "whereIn" {
		return operator
	}
	if step.name != "where" && step.name != "andWhere" {
		return nil
	}
	comparison := sharedmisc.UnwrapExpression(operator)
	if comparison != nil && ast.IsStringLiteralLike(comparison) && jskit.ToLowerCase(comparison.Text()) == "in" {
		return astkit.Argument(step.call, 2)
	}
	return nil
}

func pinsIdRow(step chainStep) bool {
	if list := sharedmisc.UnwrapExpression(builderIdList(step)); list != nil {
		return ast.IsArrayLiteralExpression(list) && !slices.ContainsFunc(list.Elements(), ast.IsSpreadElement)
	}
	if step.name != "where" && step.name != "andWhere" {
		return false
	}
	first := astkit.Argument(step.call, 0)
	filter := sharedmisc.UnwrapExpression(first)
	argumentCount := len(tsx.Arguments(step.call))
	if argumentCount == 1 && filter != nil && ast.IsObjectLiteralExpression(filter) {
		return slices.ContainsFunc(filter.Properties(), func(property *ast.Node) bool {
			name, _ := perfanalysis.PropertyName(property)
			return idColumn.Test(name)
		})
	}
	if !isIdColumn(first) {
		return false
	}
	if argumentCount == 2 {
		return true
	}
	comparison := sharedmisc.UnwrapExpression(astkit.Argument(step.call, 1))
	return argumentCount == 3 && comparison != nil && ast.IsStringLiteralLike(comparison) &&
		(comparison.Text() == "=" || comparison.Text() == "==")
}

func aggregates(step chainStep) bool {
	if !strings.HasPrefix(step.name, "select") && !strings.HasPrefix(step.name, "column") {
		return false
	}
	return slices.ContainsFunc(tsx.Arguments(step.call), func(argument *ast.Node) bool {
		return aggregateCall.Test(tsx.Text(ast.GetSourceFileOfNode(argument), tsx.Unreparse(argument)))
	})
}

// Evaluate ID constraints together with OR alternatives in builderQuery.
func listsRows(steps []chainStep, allowed []string) bool {
	for _, step := range steps {
		if !slices.Contains(allowed, step.name) || aggregates(step) {
			return false
		}
	}
	return true
}

func listQuery(label string, top, reportNode *ast.Node) *BuilderListQuery {
	return &BuilderListQuery{Label: label, Top: top, ReportNode: reportNode, Reason: NO_SCHEMA_REASON}
}

func builderQuery(label string, top, reportNode *ast.Node, steps []chainStep) *BuilderListQuery {
	var idLists []*ast.Node
	var alternatives []chainStep
	lastAltIndex := -1
	for index, step := range steps {
		if list := builderIdList(step); list != nil {
			idLists = append(idLists, list)
		}
		if step.name == "orWhere" || step.name == "orWhereIn" {
			alternatives = append(alternatives, step)
			lastAltIndex = index
		}
	}
	query := listQuery(label, top, reportNode)
	if len(alternatives) == 0 && slices.ContainsFunc(steps, pinsIdRow) {
		return nil
	}
	if len(alternatives) > 0 {
		// `steps` is reversed (chain top to root); an ID list chained after `orWhere` is ambiguous.
		if len(idLists) > 1 && slices.ContainsFunc(steps[:lastAltIndex], func(step chainStep) bool {
			return builderIdList(step) != nil
		}) {
			return nil
		}
		var altIdLists []*ast.Node
		for _, step := range alternatives {
			if step.name == "orWhereIn" {
				step.name = "whereIn"
			} else {
				step.name = "where"
			}
			if list := builderIdList(step); list != nil {
				altIdLists = append(altIdLists, list)
			} else if !pinsIdRow(step) {
				return query
			}
		}
		if slices.ContainsFunc(steps[lastAltIndex+1:], pinsIdRow) {
			if len(altIdLists) == 0 {
				return nil
			}
			query.AlternativeIdLists = altIdLists
			return query
		}
		if len(idLists) == 0 {
			return query
		}
		if len(altIdLists) > 0 {
			if len(idLists) > 1 {
				query.IntersectingIdLists = idLists
				query.AlternativeIdLists = altIdLists
			} else {
				query.AlternativeIdLists = append(idLists, altIdLists...)
			}
			return query
		}
	}
	if len(idLists) == 1 {
		query.IdList = idLists[0]
	} else if len(idLists) > 1 {
		query.IntersectingIdLists = idLists
	}
	return query
}

// KnexTableList recognises `await knex('users')`: a bare table read with no step at all selects every row.
func KnexTableList(call *ast.Node, context *rule.Context) *BuilderListQuery {
	if len(tsx.Arguments(call)) != 1 || !isChainTop(call) || isHeldBuilder(call) {
		return nil
	}
	expression := tsx.Unreparse(call.Expression())
	if !isPackageType(context, expression, []string{"knex"}, []string{"Knex"}) {
		return nil
	}
	return listQuery("This Knex query", call, expression)
}

// `knex('users').where(...)` or `knex.select('*').from('users')`.
func knexList(call, access *ast.Node, context *rule.Context) *BuilderListQuery {
	if !slices.Contains(knexListSteps, access.Name().Text()) || !isChainTop(call) || isHeldBuilder(call) {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"knex"}) {
		return nil
	}
	steps, root := builderChain(call)
	if !listsRows(steps, knexListSteps) {
		return nil
	}
	fromTable := ast.IsCallExpression(root) && isPackageType(context, tsx.Unreparse(root.Expression()), []string{"knex"}, []string{"Knex"})
	if !fromTable && !slices.ContainsFunc(steps, func(step chainStep) bool { return step.name == "from" }) {
		return nil
	}
	return builderQuery("This Knex query", call, access.Name(), steps)
}

// `Person.query().where(...)`: Objection's static `query()` on a model class.
func objectionList(call, access *ast.Node, context *rule.Context) *BuilderListQuery {
	method := access.Name().Text()
	if (method != "query" && !slices.Contains(objectionListSteps, method)) || !isChainTop(call) || isHeldBuilder(call) {
		return nil
	}
	steps, _ := builderChain(call)
	if len(steps) == 0 || steps[len(steps)-1].name != "query" {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), steps[len(steps)-1].access, context.Checker, []string{"objection"}) {
		return nil
	}
	filters := steps[:len(steps)-1]
	if !listsRows(filters, objectionListSteps) {
		return nil
	}
	return builderQuery("This Objection query", call, access.Name(), filters)
}

// `db.selectFrom('users').selectAll().execute()`.
func kyselyList(call, access *ast.Node, context *rule.Context) *BuilderListQuery {
	if access.Name().Text() != "execute" || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"kysely"}) {
		return nil
	}
	steps, _ := builderChain(call)
	if len(steps) < 2 || steps[len(steps)-1].name != "selectFrom" {
		return nil
	}
	filters := steps[1 : len(steps)-1]
	if !listsRows(filters, kyselyListSteps) {
		return nil
	}
	return builderQuery("selectFrom().execute()", call, access.Name(), filters)
}

// A filter on `_id` returns at most as many documents as it lists.
func filtersById(filter *ast.Node) bool {
	literal := sharedmisc.UnwrapExpression(filter)
	if literal == nil {
		return false
	}
	if !ast.IsObjectLiteralExpression(literal) || slices.ContainsFunc(literal.Properties(), ast.IsSpreadAssignment) {
		return true
	}
	for _, property := range literal.Properties() {
		name, _ := perfanalysis.PropertyName(property)
		if name != "_id" {
			continue
		}
		if !ast.IsPropertyAssignment(property) {
			return true
		}
		value := sharedmisc.UnwrapExpression(property.Initializer())
		if !ast.IsObjectLiteralExpression(value) {
			return true
		}
		hasOperator := false
		for _, key := range value.Properties() {
			keyName, _ := perfanalysis.PropertyName(key)
			if keyName == "$eq" || keyName == "$in" {
				return true
			}
			hasOperator = hasOperator || strings.HasPrefix(keyName, "$")
		}
		return !hasOperator
	}
	return false
}

func lastBuilderProperty(literal *ast.Node, name string) *ast.Node {
	for _, property := range slices.Backward(literal.Properties()) {
		if propertyName, _ := perfanalysis.PropertyName(property); propertyName == name {
			return property
		}
	}
	return nil
}

// A known fixed-size array bounds the rows, even when its individual IDs come from a request.
func mongoIdList(filter *ast.Node) *ast.Node {
	literal := sharedmisc.UnwrapExpression(filter)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) || slices.ContainsFunc(literal.Properties(), ast.IsSpreadAssignment) {
		return nil
	}
	id := lastBuilderProperty(literal, "_id")
	if id == nil || !ast.IsPropertyAssignment(id) {
		return nil
	}
	value := sharedmisc.UnwrapExpression(id.Initializer())
	if value == nil || !ast.IsObjectLiteralExpression(value) || slices.ContainsFunc(value.Properties(), ast.IsSpreadAssignment) {
		return nil
	}
	if lastBuilderProperty(value, "$eq") != nil {
		return nil
	}
	operator := lastBuilderProperty(value, "$in")
	if operator == nil {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(operator) {
		return operator.Name()
	}
	if !ast.IsPropertyAssignment(operator) {
		return nil
	}
	array := sharedmisc.UnwrapExpression(operator.Initializer())
	if !ast.IsArrayLiteralExpression(array) || slices.ContainsFunc(array.Elements(), ast.IsSpreadElement) {
		return tsx.Unreparse(operator.Initializer())
	}
	return nil
}

// A zero limit is unlimited. An undefined find option omits the limit.
func includesUnboundedMongoLimit(valueType *checker.Type, optional bool) bool {
	if valueType.IsUnion() {
		return slices.ContainsFunc(valueType.Types(), func(member *checker.Type) bool {
			return includesUnboundedMongoLimit(member, optional)
		})
	}
	if optional && valueType.Flags()&checker.TypeFlagsUndefined != 0 {
		return true
	}
	return valueType.IsNumberLiteral() && valueType.AsLiteralType().Value() == jsnum.Number(0)
}

func hasUnboundedMongoLimit(expression *ast.Node, typeChecker *checker.Checker, optional bool) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return false
	}
	useSiteType := typeChecker.GetTypeAtLocation(value)
	if includesUnboundedMongoLimit(useSiteType, optional) {
		return true
	}
	if useSiteType.Flags()&checker.TypeFlagsNumber == 0 || !ast.IsIdentifier(value) {
		return false
	}
	initializer := sharedmisc.ConstInitializer(value, typeChecker)
	return initializer != nil && includesUnboundedMongoLimit(typeChecker.GetTypeAtLocation(initializer), optional)
}

func lacksMongoLimit(options *ast.Node, typeChecker *checker.Checker) bool {
	literal := sharedmisc.UnwrapExpression(options)
	if literal == nil {
		return true
	}
	if !ast.IsObjectLiteralExpression(literal) || slices.ContainsFunc(literal.Properties(), ast.IsSpreadAssignment) {
		return false
	}
	limit := lastBuilderProperty(literal, "limit")
	if limit == nil {
		return true
	}
	if ast.IsShorthandPropertyAssignment(limit) {
		return hasUnboundedMongoLimit(limit.Name(), typeChecker, true)
	}
	return ast.IsPropertyAssignment(limit) && hasUnboundedMongoLimit(limit.Initializer(), typeChecker, true)
}

// `collection.find(filter).sort(...).toArray()`.
func mongodbList(call, access *ast.Node, context *rule.Context) *BuilderListQuery {
	packages := []string{"mongodb"}
	if access.Name().Text() != "toArray" || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, packages) {
		return nil
	}
	steps, _ := builderChain(call)
	if len(steps) < 2 || steps[len(steps)-1].name != "find" {
		return nil
	}
	find := steps[len(steps)-1]
	modifiers := steps[1 : len(steps)-1]
	var limit *ast.Node
	for _, step := range modifiers {
		if step.name == "limit" {
			if limit == nil {
				limit = step.call
			}
		} else if !slices.Contains(mongodbCursorSteps, step.name) {
			return nil
		}
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), find.access, context.Checker, packages) {
		return nil
	}
	filter, options := astkit.Argument(find.call, 0), astkit.Argument(find.call, 1)
	idList := mongoIdList(filter)
	if limit != nil {
		if !hasUnboundedMongoLimit(astkit.Argument(limit, 0), context.Checker, false) {
			return nil
		}
	} else if !lacksMongoLimit(options, context.Checker) {
		return nil
	}
	if filter != nil && idList == nil && filtersById(filter) {
		return nil
	}
	query := listQuery("find().toArray()", call, access.Name())
	query.IdList = idList
	return query
}

// `const [rows] = await pool.query(...)`: mysql2 resolves to a [rows, fields] pair.
func destructuredRows(call *ast.Node) *ast.Node {
	awaited := tsx.Parent(call)
	if !ast.IsAwaitExpression(awaited) {
		return nil
	}
	declaration := tsx.Parent(awaited)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsArrayBindingPattern(declaration.Name()) {
		return nil
	}
	elements := declaration.Name().Elements()
	if len(elements) == 0 {
		return nil
	}
	first := elements[0]
	if ast.IsBindingElement(first) && first.AsBindingElement().DotDotDotToken == nil && first.Name() != nil && ast.IsIdentifier(first.Name()) {
		return first.Name()
	}
	return nil
}

// A use of the binding itself, not a property key or a shadowing local of the same name.
func isSameBinding(use, binding *ast.Node, context *rule.Context) bool {
	parent := tsx.Parent(use)
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == use {
		symbol = context.Checker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = context.Checker.GetSymbolAtLocation(use)
	}
	bindingSymbol := context.Checker.GetSymbolAtLocation(binding)
	return bindingSymbol != nil && len(bindingSymbol.Declarations) > 0 && symbol != nil &&
		len(symbol.Declarations) > 0 && symbol.Declarations[0] == bindingSymbol.Declarations[0]
}

// `connection.query('SELECT ...')` or `pool.execute('SELECT ...')`.
func mysql2List(call, access *ast.Node, context *rule.Context) *BuilderListQuery {
	method := access.Name().Text()
	if (method != "query" && method != "execute") || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mysql2"}) {
		return nil
	}
	text := sharedmisc.UnwrapExpression(astkit.Argument(call, 0))
	if text == nil || !ast.IsStringLiteralLike(text) || !IsUnboundedSelect(text.Text(), SqlDialectMysql) {
		return nil
	}
	list := listQuery("SELECT without LIMIT", call, access.Name())
	rows := destructuredRows(call)
	if rows == nil {
		return list
	}
	list.Reaches = func(handler model.RequestHandlerFunction) bool {
		return slices.ContainsFunc(requestsources.IdentifiersNamed(handler.Body(), rows.Text(), rows), func(use *ast.Node) bool {
			return isSameBinding(use, rows, context) && requestsources.ReachesResponse(use, handler)
		})
	}
	return list
}

// The SQL text of `db.prepare('...')`, inline or through a `const` statement.
func preparedText(statement *ast.Node, context *rule.Context) (string, bool) {
	prepare := sharedmisc.UnwrapExpression(statement)
	if ast.IsIdentifier(prepare) {
		prepare = perfanalysis.InitializerOf(prepare, context.Checker)
	}
	if prepare == nil || !ast.IsCallExpression(prepare) {
		return "", false
	}
	expression := tsx.Unreparse(prepare.Expression())
	if !ast.IsPropertyAccessExpression(expression) || expression.Name().Text() != "prepare" {
		return "", false
	}
	text := sharedmisc.UnwrapExpression(astkit.Argument(prepare, 0))
	if text == nil || !ast.IsStringLiteralLike(text) {
		return "", false
	}
	return text.Text(), true
}

// `db.prepare('SELECT ...').all()`.
func betterSqliteList(call, access *ast.Node, context *rule.Context) *BuilderListQuery {
	if access.Name().Text() != "all" || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"better-sqlite3", "@types/better-sqlite3"}) {
		return nil
	}
	text, ok := preparedText(access.Expression(), context)
	if !ok || !IsUnboundedSelect(text, SqlDialectSqlite) {
		return nil
	}
	return listQuery("SELECT without LIMIT", call, access.Name())
}

var BuilderListRecognisers = []BuilderListRecogniser{
	knexList,
	objectionList,
	kyselyList,
	mongodbList,
	mysql2List,
	betterSqliteList,
}
