package orm

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormtypeorm"
)

const unitID = "O-perf-orm"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "orm/unbounded-list-queries#check", Unit: unitID,
		Rules: []string{ormtypeorm.RULE_ID},
		Node:  UnboundedListQueriesCheck,
	}, rule.Entry{
		Hook: perf.HookTaggedTemplate, Name: "datastores/postgres-js#checkPostgresJsTemplate", Unit: unitID,
		Rules: []string{"pg-query-in-loop", "pg-count-materialization", "pg-first-materialization", "pg-filter-materialization", "pg-top-k-materialization"},
		Node:  CheckPostgresJsTemplate,
	}, rule.Entry{
		Hook: perf.HookTaggedTemplate, Name: "orm/postgres-js-paging#check", Unit: unitID,
		Rules: []string{ormtypeorm.RULE_ID, "orm-deep-offset"},
		Node:  Check,
	})
}
