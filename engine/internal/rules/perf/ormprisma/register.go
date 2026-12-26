package ormprisma

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-perf-orm-prisma"

func init() {
	rule.RegisterDirect(rule.Direct{
		Checker: "perf", Entry: "checkSchemaFile", Unit: unitID,
		Run: func(call *rule.DirectCall) ([]*rule.Finding, error) {
			return checkSchemaFile(&rule.Context{Scan: call.Scan, Program: call.Program}, call.Root), nil
		},
	})
	// Site fixes run in Node, after the schema findings compared by the fixture runner.
	for _, entry := range []string{"checkRedundantSchemaIndexes", "checkRedundantSchemaIndexes.attachSiteFixes"} {
		rule.RegisterDirect(rule.Direct{
			Checker: "perf", Entry: entry, Unit: unitID, Run: replayRedundantSchemaIndexes,
		})
	}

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

func replayRedundantSchemaIndexes(call *rule.DirectCall) ([]*rule.Finding, error) {
	var options struct {
		Dialect string `json:"dialect"`
	}
	if raw := call.Arguments["options"]; raw != nil {
		if err := json.Unmarshal(raw, &options); err != nil {
			return nil, err
		}
	}
	context := &rule.Context{Scan: call.Scan, Program: call.Program}
	return checkRedundantSchemaIndexes(context, call.Root, schemaIndexOptions{dialect: options.Dialect}), nil
}
