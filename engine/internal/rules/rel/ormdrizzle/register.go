package ormdrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-rel-orm-drizzle"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/drizzle-write-preflight#checkWritePreflight", Unit: unitID,
		Rules: []string{"drizzle-write-preflight"},
		Guard: perf.IncludesDrizzle,
		Node:  func(context *rule.Context, call *ast.Node) { CheckWritePreflight(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "request/upload-limits#check", Unit: unitID,
		Rules: []string{"upload-without-size-limit"},
		Node:  func(context *rule.Context, call *ast.Node) { UploadLimitsCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/find-then-create#check", Unit: unitID,
		Rules: []string{"find-then-create-race"},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/mongodb-uncast-id#check", Unit: unitID,
		Rules: []string{"mongodb-uncast-id"},
		Node:  func(context *rule.Context, call *ast.Node) { MongodbUncastIdCheck(call, context) },
	})
}
