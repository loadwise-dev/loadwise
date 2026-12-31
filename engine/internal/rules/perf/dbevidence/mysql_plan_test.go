package dbevidence

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestMySQLPlanOperatorOrderAndScanEvidence(t *testing.T) {
	block, err := jskit.JSONParseBytes([]byte(`{
		"cost_info":{"query_cost":"235.7"},
		"using_filesort":true,"using_temporary_table":true,
		"nested_loop":[
			{"table":{"table_name":"a","access_type":"ALL","attached_condition":"x", "rows_examined_per_scan":"123"}},
			{"table":{"table_name":"b","access_type":"ALL","rows_produced_per_join":9}},
			{"ordering_operation":{"using_filesort":true,"cost_info":{"sort_cost":"12"},
				"table":{"table_name":"c","access_type":"ALL","attached_condition":"y","rows_examined_per_scan":0,"rows_produced_per_join":"10000"}}}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	want := mysqlPlan{
		QueryCost: 235.7,
		Scans:     []mysqlScan{{Table: &mysqlTableName{Name: "a"}, RowsPerScan: 123.0, planName: "a"}, {Table: &mysqlTableName{Name: "c"}, planName: "c"}},
		Operators: []mysqlOperator{
			{Kind: "filesort", EstimatedRows: 10000},
			{Kind: "temporary table", EstimatedRows: 10000},
			{Kind: "filesort", EstimatedRows: 10000, Cost: 12.0},
		},
	}
	if got := InspectMySQLPlan(block, ""); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestMySQLPlanDoesNotBorrowDerivedRows(t *testing.T) {
	block, err := jskit.JSONParseBytes([]byte(`{
		"cost_info":{"query_cost":"unknown"},
		"using_filesort":true,
		"grouping_operation":{
			"using_temporary_table":true,
			"table":{"rows_produced_per_join":90000}
		},
		"nested_loop":[
			{"table":{"rows_produced_per_join":90000}},
			{"ordering_operation":{"using_filesort":true,"table":{"rows_produced_per_join":" "}}}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	got := InspectMySQLPlan(block, "")
	if got.QueryCost != nil || len(got.Scans) != 0 || !reflect.DeepEqual(got.Operators, []mysqlOperator{{Kind: "temporary table", EstimatedRows: 90000}}) {
		t.Fatalf("unexpected plan evidence %#v", got)
	}
}
