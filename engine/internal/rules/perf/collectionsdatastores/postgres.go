package collectionsdatastores

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var pgReceivers = []string{"Pool", "Client", "ClientBase", "PoolClient"}

// A deliberately small SQL grammar excludes LIMIT, locks, arbitrary functions and multiple statements.
const identifier = `[a-z_][a-z0-9_$]*`
const qualifiedName = identifier + `(?:\.` + identifier + `)?`
const projection = `(?:\*|` + qualifiedName + `(?:\s*,\s*` + qualifiedName + `)*)`
const parameter = `\$[1-9]\d*`
const parameterFilter = qualifiedName + `\s*(?:(?:=|<>|!=|<=|>=|<|>)\s*` + parameter + `|=\s*any\s*\(\s*` + parameter + `\s*\))`
const filterList = parameterFilter + `(?:\s+(?:and|or)\s+` + parameterFilter + `)*`
const selectFrom = `^\s*select\s+(?<projection>` + projection + `)\s+from\s+` + qualifiedName +
	`(?:\s+where\s+(?:` + filterList + `|\(\s*` + filterList + `\s*\)))?`
const statementEnd = `\s*(?:;\s*)?$`
const sortColumn = qualifiedName + `(?:\s+(?:asc|desc))?(?:\s+nulls\s+(?:first|last))?`
const orderBy = `(?:\s+order\s+by\s+` + sortColumn + `(?:\s*,\s*` + sortColumn + `)*)?`

var countRead = jsre.MustCompile(selectFrom+statementEnd, "i")
var firstRead = jsre.MustCompile(selectFrom+orderBy+statementEnd, "i")
var singleLookup = jsre.MustCompile(`^\s*select\s+`+projection+`\s+from\s+`+qualifiedName+`\s+where\s+`+qualifiedName+`\s*=\s*\$1`+statementEnd, "i")

var nonBatchableCommand = jsre.MustCompile(`^\s*(?:set|reset|begin|start|commit|end|abort|rollback|savepoint|release|create|drop|alter|truncate|explain|listen|unlisten|notify)\b`, "i")
var rowObjectOptions = map[string]bool{"text": true, "values": true, "name": true}

var anyArrayQuery = jsre.MustCompile(`^\s*select\b[^;'"]*\bwhere\s+[\w.]+\s*=\s*any\s*\(\s*\$1\s*\)(?:\s*;)?$`, "i")
var projectedFieldName = jsre.MustCompile(`^[a-z_][a-z0-9_$]*$`, "")

// IsSinglePostgresLookup accepts a plain read with one scalar equality, excluding batches and locks.
func IsSinglePostgresLookup(statement string) bool {
	return singleLookup.Test(statement)
}

// Use the same static keys for the method, its result and the diagnostic location.
func postgresMemberName(access *ast.Node) *ast.Node {
	if ast.IsPropertyAccessExpression(access) {
		return access.Name()
	}
	if !ast.IsElementAccessExpression(access) {
		return nil
	}
	key := skipOuterExpressions(access.AsElementAccessExpression().ArgumentExpression)
	if ast.IsStringLiteralLike(key) {
		return key
	}
	return nil
}

func queryMember(call *ast.Node) *ast.Node {
	access := skipOuterExpressions(call.Expression())
	if name := postgresMemberName(access); name != nil && name.Text() == "query" {
		return access
	}
	return nil
}

// literalQueryText returns the text and true, or false for undefined.
func literalQueryText(argument *ast.Node) (string, bool) {
	if ast.IsStringLiteralLike(argument) {
		return argument.Text(), true
	}
	if !ast.IsObjectLiteralExpression(argument) {
		return "", false
	}

	queryText := ""
	found := false
	for _, property := range argument.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return "", false
		}
		if ast.IsComputedPropertyName(property.Name()) {
			return "", false
		}
		// A custom Query object submits its own work and can return its own result shape.
		if property.Name().Text() == "submit" || property.Name().Text() == "__proto__" {
			return "", false
		}
		if property.Name().Text() != "text" {
			continue
		}
		if !ast.IsPropertyAssignment(property) || !ast.IsStringLiteralLike(tsx.Unreparse(property.Initializer())) {
			return "", false
		}
		queryText = tsx.Unreparse(property.Initializer()).Text()
		found = true
	}
	return queryText, found
}

// Session, transaction and schema commands carry no per-item data, so there is nothing to fold into
// one query.
func leadingQueryText(argument *ast.Node) (string, bool) {
	leading := skipOuterExpressions(argument)
	for ast.IsBinaryExpression(leading) && leading.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		leading = skipOuterExpressions(leading.AsBinaryExpression().Left)
	}
	if ast.IsTemplateExpression(leading) {
		return leading.AsTemplateExpression().Head.Text(), true
	}
	if ast.IsStringLiteralLike(leading) {
		return leading.Text(), true
	}
	return literalQueryText(argument)
}

func runsNonBatchableCommand(argument *ast.Node) bool {
	text, found := leadingQueryText(argument)
	return found && nonBatchableCommand.Test(text)
}

// `for (const statement of statements) client.query(statement)`: the SQL text is the item itself,
// so there is no per-item value to fold into a parameter array.
func runsLoopItemAsSql(call *ast.Node, typeChecker *checker.Checker) bool {
	argument := skipOuterExpressions(astkit.Argument(call, 0))
	if !ast.IsIdentifier(argument) {
		return false
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(argument); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!ast.IsVariableDeclarationList(tsx.Parent(declaration)) ||
		!ast.IsForOfStatement(tsx.Parent(tsx.Parent(declaration))) {
		return false
	}
	loop := tsx.Parent(tsx.Parent(declaration))
	return ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(call) &&
		loop.Statement().Pos() <= call.Pos() &&
		call.End() <= loop.Statement().End()
}

// A loop that applies raw SQL items in order (a migration runner) also writes its ledger row in
// that order. Each analysis context memoizes its own results because they depend on type information.
var orderedStatementOwners = rule.NewKey[map[*ast.Node]bool](unitID + ".orderedStatementOwners")

func appliesOrderedStatements(owner model.RepeatOwner, context *rule.Context) bool {
	owners := orderedStatementOwners.InFile(context, func() map[*ast.Node]bool { return map[*ast.Node]bool{} })
	result, known := owners[owner]
	if !known {
		result = scansOrderedStatements(owner, context)
		owners[owner] = result
	}
	return result
}

func scansOrderedStatements(owner model.RepeatOwner, context *rule.Context) bool {
	var scope *ast.Node
	if ast.IsFunctionLike(owner) {
		scope = owner.Body()
	} else {
		scope = owner.Statement()
	}
	if scope == nil {
		return false
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) && len(astkit.Arguments(node)) != 0 {
			method := queryMember(node)
			// Preserve the existing dot-call heuristic and require pg type evidence for new call shapes.
			if method != nil &&
				runsLoopItemAsSql(node, context.Checker) &&
				((method == expressionOf(node) && ast.IsPropertyAccessExpression(method)) ||
					isPackageType(context, expressionOf(method), requestnode.PG_PACKAGES, pgReceivers)) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(scope)
}

func accessedProperty(receiver *ast.Node, name string) *ast.Node {
	expression := sharedmisc.OutermostExpression(receiver)
	access := tsx.Parent(expression)
	if key := postgresMemberName(access); key != nil && key.Text() == name && expressionOf(access) == expression {
		return access
	}
	return nil
}

// DirectRowCount returns the `.length` access that is read as the row count; nil where TypeScript returns undefined.
func DirectRowCount(rows *ast.Node) *ast.Node {
	length := accessedProperty(rows, "length")
	if length == nil {
		return nil
	}

	countUsage := sharedmisc.OutermostExpression(length)
	if ast.IsAssignmentTarget(countUsage) || queryloopsquery.IsDiscardedValue(countUsage) {
		return nil
	}
	parent := tsx.Parent(countUsage)
	if ast.IsReturnStatement(parent) ||
		ast.IsArrowFunction(parent) ||
		ast.IsVariableDeclaration(parent) ||
		ast.IsPropertyAssignment(parent) {
		return length
	}
	if ast.IsCallExpression(parent) {
		for _, argument := range astkit.Arguments(parent) {
			if argument == countUsage {
				return length
			}
		}
	}
	if ast.IsBinaryExpression(parent) &&
		(tsx.Unreparse(parent.AsBinaryExpression().Right) == countUsage || parent.AsBinaryExpression().OperatorToken.Kind != ast.KindCommaToken) {
		return length
	}
	return nil
}

func readsProjectedField(queryArgument *ast.Node, projectionText string, field string) bool {
	if queryArgument != nil && ast.IsObjectLiteralExpression(queryArgument) {
		for _, property := range queryArgument.Properties() {
			if property.Name() == nil || ast.IsComputedPropertyName(property.Name()) || !rowObjectOptions[property.Name().Text()] {
				return false
			}
		}
	}
	if !projectedFieldName.Test(field) {
		return false
	}
	if projectionText == "*" {
		return true
	}
	for column := range strings.SplitSeq(projectionText, ",") {
		parts := strings.Split(jskit.Trim(column), ".")
		if jskit.ToLowerCase(parts[len(parts)-1]) == field {
			return true
		}
	}
	return false
}

type RowReads struct {
	Count *ast.Node
	// The node a first-row finding is reported at.
	First      *ast.Node
	ClientSide *queryloopsquery.ClientSideQueryResult
}

func CheckPostgresCall(call *ast.Node, context *rule.Context) {
	typeChecker := context.Checker
	method := queryMember(call)
	if method == nil || len(astkit.Arguments(call)) == 0 {
		return
	}

	repeated := collections.IsRepeated(call, typeChecker)
	// pg ships no types, so untyped JavaScript leaves `result.rows.map(...)` unrecognised as an array.
	var untypedOwner *ast.Node
	if !repeated {
		untypedOwner = collections.UntypedIterationCallback(call, typeChecker)
	}
	awaited := queryloopsquery.AwaitedResult(call)
	var rows *ast.Node
	if awaited != nil {
		rows = accessedProperty(awaited, "rows")
	}
	reads := RowReads{}
	if rows != nil {
		// The TS object literal evaluates count, first, clientSide in this order.
		reads.Count = DirectRowCount(rows)
		reads.First = queryloopsquery.PostgresFirstIndex(rows, typeChecker)
		reads.ClientSide = queryloopsquery.PostgresClientSideQuery(rows, typeChecker)
	}
	readsRows := reads.Count != nil || reads.First != nil || reads.ClientSide != nil
	if !repeated && untypedOwner == nil && !readsRows {
		return
	}
	if !isPackageType(context, expressionOf(method), requestnode.PG_PACKAGES, pgReceivers) {
		return
	}

	owner := untypedOwner
	if repeated {
		owner = collections.FindRepeatOwner(call, typeChecker)
	}
	if owner != nil && reportsLoopQuery(call, owner, context) {
		reason := ""
		if untypedOwner != nil {
			reason = collections.UNTYPED_COLLECTION_REASON
		}
		context.Report(
			postgresMemberName(method),
			"pg-query-in-loop",
			"This pg query can run once per iteration, adding a round trip per item. Batch independent reads into one query such as `WHERE id = ANY($1)` and map rows by key; keep scope predicates and the transaction client.",
			reason,
			nil,
		)
	}
	if readsRows {
		reportRowMaterialization(call, reads, context)
	}
}

func reportsLoopQuery(call *ast.Node, owner model.RepeatOwner, context *rule.Context) bool {
	parameters := skipOuterExpressions(astkit.Argument(call, 1))
	queryText, _ := literalQueryText(astkit.Argument(call, 0))
	if parameters != nil &&
		ast.IsArrayLiteralExpression(parameters) &&
		len(parameters.Elements()) == 1 &&
		anyArrayQuery.Test(jskit.TrimEnd(queryText)) &&
		queryloopsquery.IsBatchCollection(parameters.Elements()[0], owner, context.Checker, 0) {
		return false
	}
	return !runsNonBatchableCommand(astkit.Argument(call, 0)) &&
		!runsLoopItemAsSql(call, context.Checker) &&
		!appliesOrderedStatements(owner, context) &&
		!ormorm.IsSequentialByDesign(call, owner) &&
		queryloopsquery.ShouldReportLoopQuery(call, context.Checker, model.LoopQueryOptions{Owner: owner})
}

func reportRowMaterialization(call *ast.Node, reads RowReads, context *rule.Context) {
	queryText, _ := literalQueryText(astkit.Argument(call, 0))
	if queryText != "" {
		ReportRowReads(queryText, astkit.Argument(call, 0), reads, context)
	}
}

// `queryArgument` is the pg query argument whose options decide whether rows are objects; postgres.js
// passes none.
func ReportRowReads(queryText string, queryArgument *ast.Node, reads RowReads, context *rule.Context) {
	if reads.Count != nil && countRead.Test(queryText) {
		context.Report(
			postgresMemberName(reads.Count),
			"pg-count-materialization",
			"This SELECT transfers every matching row just to count them. Use `SELECT count(*) AS total ...` and convert the bigint string result with `Number()` or `BigInt()`.",
			"",
			nil,
		)
	}
	if reads.First != nil && firstRead.Test(queryText) {
		context.Report(
			reads.First,
			"pg-first-materialization",
			"This SELECT transfers every matching row but only the first is read. Add `LIMIT 1` to the query and keep a deterministic `ORDER BY` when the chosen row matters.",
			"",
			nil,
		)
	}
	if reads.ClientSide != nil {
		reportClientSideQuery(queryText, queryArgument, reads.ClientSide, context)
	}
}

func reportClientSideQuery(
	queryText string,
	queryArgument *ast.Node,
	clientSide *queryloopsquery.ClientSideQueryResult,
	context *rule.Context,
) {
	var projectionText string
	var hasProjection bool
	if match := firstRead.Exec(queryText); match != nil {
		projectionText, hasProjection = match.Named("projection")
	}
	if !hasProjection || !readsProjectedField(queryArgument, projectionText, clientSide.Field) {
		return
	}
	if clientSide.Method.Text() == "filter" {
		context.Report(
			clientSide.Method,
			"pg-filter-materialization",
			"This SELECT transfers rows that JavaScript then filters by one field. Move the test into SQL with `WHERE field = $1`; check type, NULL and collation semantics match the JavaScript comparison.",
			"",
			nil,
		)
	} else {
		context.Report(
			clientSide.Method,
			"pg-top-k-materialization",
			"This SELECT transfers all rows that JavaScript then sorts and truncates. Use `ORDER BY column "+clientSide.Direction+", id ASC LIMIT $1` in SQL; keep numeric conversion, NULL ordering and tie-breaking.",
			"",
			nil,
		)
	}
}
