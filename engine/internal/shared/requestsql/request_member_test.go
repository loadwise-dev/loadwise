package requestsql_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A cast or non-null assertion on `req.query` does not change where the value comes from.
func TestRequestInputThroughACast(t *testing.T) {
	cases := map[string]int{
		"req.query.page":                         1,
		"(req.query as { page: number }).page":   1,
		"req.query!.page":                        1,
		"(req.query).page":                       1,
		"(req.session as { page: number }).page": 0,
	}
	for read, want := range cases {
		project := testprogram.New(t, map[string]string{
			"a.ts": "declare function sink(value: unknown): void;\nexport function handler(req: any) { sink(" + read + "); }",
		})
		file := project.File(t, "a.ts")
		value := testprogram.SinkArgument(t, file, "sink")
		handler := testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsFunctionDeclaration(node) && node.Body() != nil
		})
		if got := requestsql.TraceInputs(value, handler, requestsql.RequestInputOf(handler)); len(got) != want {
			t.Errorf("TraceInputs(%q) found %d inputs, want %d", read, len(got), want)
		}
	}
}
