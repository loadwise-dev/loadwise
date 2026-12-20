// Port of lib/performance/request/sql-call-shapes.ts.
// Raw-SQL call shapes shared by sql-select-star-in-query and webhook-missing-idempotency-check:
// which packages expose query methods, and the SQL text of a call argument when it is static.
package requestframework

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// SQL_QUERY_PACKAGES is read-only after initialisation.
var SQL_QUERY_PACKAGES = []string{
	"pg",
	"@types/pg",
	"pg-pool",
	"@types/pg-pool",
	"mysql2",
	"knex",
	"@prisma/client",
	".prisma",
}

// SQL_QUERY_METHODS is read-only after initialisation.
var SQL_QUERY_METHODS = map[string]bool{
	"query":           true,
	"execute":         true,
	"raw":             true,
	"$queryRawUnsafe": true,
	"rawQuery":        true,
}

// StaticSqlText returns ("", false) where the TS returns undefined.
func StaticSqlText(node *ast.Node) (string, bool) {
	if node == nil {
		return "", false
	}
	expression := callsyntax.SkipOuterExpressions(node)
	if ast.IsStringLiteralLike(expression) {
		return expression.Text(), true
	}
	if ast.IsTemplateExpression(expression) {
		template := expression.AsTemplateExpression()
		var text strings.Builder
		text.WriteString(template.Head.Text())
		for _, span := range template.TemplateSpans.Nodes {
			text.WriteString(" ? ")
			text.WriteString(span.AsTemplateSpan().Literal.Text())
		}
		return text.String(), true
	}
	return "", false
}
