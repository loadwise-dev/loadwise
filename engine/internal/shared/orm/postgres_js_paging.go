// unbounded-list-query and orm-deep-offset for postgres.js queries, which are tagged templates
// (sql`select ...`) that the call-based checks never see.

package orm

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/orminstance"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormtypeorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const postgresJsLabel = "This postgres.js query"

// LABEL.toLowerCase(); the label is ASCII.
const postgresJsLabelLowerCase = "this postgres.js query"

// Keep substitutions positional so comment and subquery boundaries survive across template spans.
type postgresJsQuery struct {
	text   string
	values []*ast.Node
}

func postgresJsBindings(node *ast.Node) postgresJsQuery {
	template := tsx.Unreparse(node.AsTaggedTemplateExpression().Template)
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		return postgresJsQuery{text: template.Text()}
	}
	expression := template.AsTemplateExpression()
	spans := expression.TemplateSpans.Nodes
	var text strings.Builder
	text.Grow(len(expression.Head.Text()) + len(spans)*len("$1"))
	text.WriteString(expression.Head.Text())
	values := make([]*ast.Node, len(spans))
	const maxPositionDigits = 19 // Decimal digits in a positive int64.
	var digits [maxPositionDigits]byte
	for index, span := range spans {
		substitution := span.AsTemplateSpan()
		text.WriteByte('$')
		text.Write(strconv.AppendInt(digits[:0], int64(index+1), 10))
		text.WriteString(substitution.Literal.Text())
		values[index] = tsx.Unreparse(substitution.Expression)
	}
	return postgresJsQuery{text: text.String(), values: values}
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

func Check(context *rule.Context, node *ast.Node) {
	// A tagged template carries no whole-table proof, so a default scan that shows no deep offset has nothing to find.
	if context.Scan.ProofOnly(ormtypeorm.RULE_ID) && (context.Scan.ProofOnly("orm-deep-offset") || context.Scan.SkipRules["orm-deep-offset"]) {
		return
	}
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
	query := postgresJsBindings(node)
	if offsets := orminstance.PostgresOffsetBindings(query.text, query.values); len(offsets) > 0 {
		orminstance.CheckHandlerOffset(tag, "The offset of "+postgresJsLabelLowerCase, offsets, handler, context)
	}
	if limit := ormtypeorm.PostgresLimitBinding(query.text, query.values); limit != nil {
		ormtypeorm.CheckHandlerPageSize(tag, "The page size of "+postgresJsLabelLowerCase, limit, handler, context)
	}
	if !ormtypeorm.IsUnboundedSelect(query.text, "") {
		return
	}
	for _, value := range query.values {
		if mayAddSql(value, tag, context) {
			return
		}
	}
	if !requestsources.ReachesResponse(node, handler) {
		return
	}
	context.Report(tag, ormtypeorm.RULE_ID, message(postgresJsLabel, "a request handler"), ormtypeorm.NO_SCHEMA_REASON, nil)
}
