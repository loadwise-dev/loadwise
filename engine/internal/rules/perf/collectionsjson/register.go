package collectionsjson

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-perf-collections-json"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "collections/list-overfetch#check", Unit: unitID,
		Rules: []string{"list-query-overfetch"},
		Node:  func(context *rule.Context, call *ast.Node) { ListOverfetchCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "collections/list-counts#check", Unit: unitID,
		Rules: []string{"list-count-per-request"},
		Node:  func(context *rule.Context, call *ast.Node) { ListCountsCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "collections/json-clone#check", Unit: unitID,
		Rules: []string{"json-roundtrip-clone"},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	})
}
