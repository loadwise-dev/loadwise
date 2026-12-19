package ormprisma

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

const unitID = "R-perf-orm-prisma"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/prisma#checkPrismaCall", Unit: unitID,
		Rules: []string{"prisma-count-materialization", "prisma-count-for-existence", "prisma-first-materialization", "prisma-filter-materialization", "prisma-top-k-materialization", "prisma-query-in-loop"},
		Node:  func(context *rule.Context, call *ast.Node) { CheckPrismaCall(call, context) },
	}, rule.Entry{
		Hook: perf.HookTaggedTemplate, Name: "orm/prisma#checkPrismaRawTemplate", Unit: unitID,
		Rules: []string{"prisma-query-in-loop"},
		Node:  func(context *rule.Context, node *ast.Node) { CheckPrismaRawTemplate(node, context) },
	})
	for _, hook := range []rule.Hook{perf.HookCall, perf.HookTaggedTemplate} {
		rule.Register(rule.Entry{
			Hook: hook, Name: "index-rules/index-rules#checkIndexUsage", Unit: unitID,
			Rules: []string{"index-missing-filter", "index-missing-foreign-key", "index-redundant-prefix", "index-missing-order", "index-unusable-expression", "index-unusable-pattern"},
			Node:  func(context *rule.Context, node *ast.Node) { CheckIndexUsage(node, context) },
		})
	}
}
