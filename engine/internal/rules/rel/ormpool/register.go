package ormpool

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

const unitID = "R-rel-orm-pool"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/prisma-integrity#checkPrismaIntegrity", Unit: unitID,
		Rules: []string{"prisma-transaction-client-escape", "prisma-read-modify-write"},
		Node:  func(context *rule.Context, call *ast.Node) { CheckPrismaIntegrity(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/pool-last-insert-id#check", Unit: unitID,
		Rules: []string{"mysql-last-insert-id-on-pool"},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/unfiltered-writes#check", Unit: unitID,
		Rules: []string{"orm-unfiltered-write"},
		Node:  func(context *rule.Context, call *ast.Node) { UnfilteredWritesCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookTaggedTemplate, Name: "orm/unfiltered-writes#checkTemplate", Unit: unitID,
		Rules: []string{"orm-unfiltered-write"},
		Node:  func(context *rule.Context, node *ast.Node) { CheckTemplate(node, context) },
	})
}
