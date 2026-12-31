package dbevidence

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

type mysqlScan struct {
	// Table is nil when the statement's aliases leave the plan's name ambiguous.
	Table       *mysqlTableName `json:"table"`
	RowsPerScan any             `json:"rowsPerScan"`
	planName    string
}

type mysqlOperator struct {
	Kind          string  `json:"kind"`
	EstimatedRows float64 `json:"estimatedRows"`
	Cost          any     `json:"cost"`
}

type mysqlPlan struct {
	Scans     []mysqlScan     `json:"scans"`
	Operators []mysqlOperator `json:"operators"`
	QueryCost any             `json:"queryCost"`
}

func mysqlEstimate(value any) float64 {
	switch number := value.(type) {
	case string:
		if jskit.Trim(number) == "" {
			return math.NaN()
		}
	case float64:
	default:
		return math.NaN()
	}
	estimate := toNumber(value, true)
	if estimate < 0 || math.IsInf(estimate, 0) {
		return math.NaN()
	}
	return estimate
}

// Nested sorts can share a long chain of row estimates. Resolve each link
// once per plan, including links whose cardinality is unknown.
type mysqlCardinalities map[record]float64

func (estimates mysqlCardinalities) rows(input any) float64 {
	node, ok := asRecord(input)
	if !ok {
		return math.NaN()
	}
	if rows, found := estimates[node]; found {
		return rows
	}
	// Only ordering and the last join prefix preserve row count. Never
	// descend into a grouping or derived query to estimate its output.
	rows := math.NaN()
	if table, present := node.Get("table"); present {
		rows = mysqlEstimate(memberOf(table, "rows_produced_per_join"))
	} else if join, ok := memberOf(node, "nested_loop").([]any); ok {
		if len(join) > 0 {
			rows = estimates.rows(join[len(join)-1])
		}
	} else {
		rows = estimates.rows(memberOf(node, "ordering_operation"))
	}
	estimates[node] = rows
	return rows
}

func (plan *mysqlPlan) inspectNode(node record, estimates mysqlCardinalities) {
	// A full scan without a condition reads every row by design.
	if table, ok := memberOf(node, "table_name").(string); ok && memberOf(node, "access_type") == "ALL" && truthy(memberOf(node, "attached_condition")) {
		rows := toNumber(member(node, "rows_examined_per_scan"))
		if rows == 0 {
			rows = math.NaN()
		}
		plan.Scans = append(plan.Scans, mysqlScan{planName: table, RowsPerScan: finite(rows)})
	}
	filesort := memberOf(node, "using_filesort") == true
	temporary := memberOf(node, "using_temporary_table") == true
	if !filesort && !temporary {
		return
	}
	rows := estimates.rows(node)
	if math.IsNaN(rows) || rows < sizeGateRows {
		return
	}
	if filesort {
		cost := mysqlEstimate(memberOf(memberOf(node, "cost_info"), "sort_cost"))
		plan.Operators = append(plan.Operators, mysqlOperator{Kind: "filesort", EstimatedRows: rows, Cost: finite(cost)})
	}
	if temporary {
		plan.Operators = append(plan.Operators, mysqlOperator{Kind: "temporary table", EstimatedRows: rows})
	}
}

// InspectMySQLPlan reads one EXPLAIN FORMAT=JSON query block of the explained statement `sql`.
// The caller looks each scanned table up in the live catalog without sending the catalog.
func InspectMySQLPlan(block any, sql string) mysqlPlan {
	cost := toNumber(member(memberOf(block, "cost_info"), "query_cost"))
	plan := mysqlPlan{Scans: []mysqlScan{}, Operators: []mysqlOperator{}, QueryCost: finite(cost)}
	estimates := mysqlCardinalities{}
	var visit func(any)
	visit = func(value any) {
		switch node := value.(type) {
		case []any:
			for _, child := range node {
				visit(child)
			}
		case record:
			plan.inspectNode(node, estimates)
			node.Each(func(_ string, child any) { visit(child) })
		}
	}
	visit(block)
	aliases := mysqlTableAliases(sql)
	for index := range plan.Scans {
		plan.Scans[index].Table = aliases.resolve(plan.Scans[index].planName)
	}
	return plan
}
