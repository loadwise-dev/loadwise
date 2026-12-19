// Port of lib/performance/orm/postgres-js-paging.ts.
// unbounded-list-query and orm-deep-offset for postgres.js queries, which are tagged templates
// (sql`select ...`) that the call-based checks never see.

package orm

import (
	"strconv"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/orminstance"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormtypeorm"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var offsetBeforeValue = jsre.MustCompile(`\boffset\s*$`, "i")
var limitBeforeValue = jsre.MustCompile(`\blimit\s*$`, "i")

const postgresJsLabel = "This postgres.js query"

// LABEL.toLowerCase(); the label is ASCII.
const postgresJsLabelLowerCase = "this postgres.js query"

// postgresJsQueryValue is one entry of QueryText.values: the text right before a substitution and its expression.
type postgresJsQueryValue struct {
	before string
	value  *ast.Node
}

// postgresJsQuery is QueryText: the query text with `$n` for each substitution, and the text right before each
// substitution.
type postgresJsQuery struct {
	text   string
	values []postgresJsQueryValue
}

// queryText of postgres-js-paging.ts (the file declares the same name as postgres-js.ts).
func postgresJsPagingQueryText(node *ast.Node) postgresJsQuery {
	template := tsx.Unreparse(node.AsTaggedTemplateExpression().Template)
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		return postgresJsQuery{text: template.Text(), values: []postgresJsQueryValue{}}
	}
	expression := template.AsTemplateExpression()
	text := expression.Head.Text()
	spans := expression.TemplateSpans.Nodes
	values := make([]postgresJsQueryValue, 0, len(spans))
	for index, span := range spans {
		before := expression.Head.Text()
		if index != 0 {
			before = spans[index-1].AsTemplateSpan().Literal.Text()
		}
		text += "$" + strconv.Itoa(index+1) + span.AsTemplateSpan().Literal.Text()
		values = append(values, postgresJsQueryValue{before: before, value: tsx.Unreparse(span.AsTemplateSpan().Expression)})
	}
	return postgresJsQuery{text: text, values: values}
}

func containsTemplate(node *ast.Node) bool {
	return ast.IsTaggedTemplateExpression(node) || tsx.ForEachChildUntil(node, containsTemplate)
}

// A substitution that can add SQL, such as a nested sql`limit 10` fragment, may hold the limit.
// `sql(columns)` only expands identifiers or values.
func mayAddSql(value *ast.Node, tag *ast.Node, context *rule.Context) bool {
	if containsTemplate(value) {
		return true
	}
	helperCall := ast.IsCallExpression(value) && context.NodeText(tsx.Unreparse(value.Expression())) == context.NodeText(tag)
	return !helperCall && isPackageType(context, value, postgresJsPackages, nil)
}

// A fragment inside another query is judged with that query.
func isNestedFragment(node *ast.Node) bool {
	for ancestor := tsx.Parent(node); ancestor != nil; ancestor = tsx.Parent(ancestor) {
		if ast.IsTemplateSpan(ancestor) {
			return true
		}
		if ast.IsFunctionLike(ancestor) {
			return false
		}
	}
	return false
}

// Check is check of postgres-js-paging.ts.
func Check(context *rule.Context, node *ast.Node) {
	tag := tsx.Unreparse(node.AsTaggedTemplateExpression().Tag)
	if !isPackageType(context, tag, postgresJsPackages, postgresJsSqlTypes) {
		return
	}
	if isNestedFragment(node) {
		return
	}
	handler := requestsources.EnclosingRequestHandler(node)
	if handler == nil {
		return
	}
	query := postgresJsPagingQueryText(node)
	var offset, limit *postgresJsQueryValue
	for index := range query.values {
		if offsetBeforeValue.Test(requestsql.StripSqlCommentsAndLiterals(query.values[index].before, false, false, false)) {
			offset = &query.values[index]
			break
		}
	}
	if offset != nil {
		orminstance.CheckHandlerOffset(tag, "The offset of "+postgresJsLabelLowerCase, []*ast.Node{offset.value}, handler, context)
	}
	for index := range query.values {
		if limitBeforeValue.Test(requestsql.StripSqlCommentsAndLiterals(query.values[index].before, false, false, false)) {
			limit = &query.values[index]
			break
		}
	}
	if limit != nil {
		ormtypeorm.CheckHandlerPageSize(tag, "The page size of "+postgresJsLabelLowerCase, limit.value, handler, context)
	}
	if !ormtypeorm.IsUnboundedSelect(query.text, "") {
		return
	}
	for _, entry := range query.values {
		if mayAddSql(entry.value, tag, context) {
			return
		}
	}
	if !requestsources.ReachesResponse(node, handler) {
		return
	}
	context.Report(tag, ormtypeorm.RULE_ID, message(postgresJsLabel, "a request handler"), ormtypeorm.NO_SCHEMA_REASON, nil)
}
