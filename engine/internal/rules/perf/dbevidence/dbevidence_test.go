package dbevidence

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func parse(t *testing.T, text string) any {
	t.Helper()
	value, err := jskit.JSONParse(text)
	if err != nil {
		t.Fatal(err)
	}
	return decodeInput(value)
}

func findingsJSON(t *testing.T, findings []*rule.Finding) string {
	t.Helper()
	items := make([]any, len(findings))
	for index, finding := range findings {
		items[index] = &finding.Object
	}
	return jskit.JSONStringify(items)
}

func TestInspectPlanTotalsPostgresLoops(t *testing.T) {
	document := parse(t, `[{"Plan":{"Node Type":"Nested Loop","Actual Rows":6,"Actual Loops":1,"Plans":[
		{"Node Type":"Seq Scan","Actual Rows":2,"Actual Loops":5,"Rows Removed by Filter":198},
		{"Node Type":"Seq Scan","Actual Rows":0,"Actual Loops":0,"Rows Removed by Filter":1000}]}}]`)
	inspection, err := InspectPlan(document)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"ruleId":"pg-sequential-scan","node":"Seq Scan","path":"Plan.Plans[0]","examined":1000,"returned":10,"loops":5,"message":"` + sequentialScanMessage + `"}]`
	if got := findingsJSON(t, inspection.Findings); got != want || inspection.Engine != "postgresql" {
		t.Fatalf("got %s %s", inspection.Engine, got)
	}
}

func TestInspectPlanRejectsInconsistentMongoSpill(t *testing.T) {
	document := parse(t, `{"executionStats":{"nReturned":1,"totalDocsExamined":1,"executionStages":{"stage":"SORT","usedDisk":false,"spills":2}}}`)
	if _, err := InspectPlan(document); err == nil || err.Error() != "Inconsistent MongoDB sort spill statistics." {
		t.Fatalf("got %v", err)
	}
	if _, err := InspectPlan(parse(t, `{}`)); err == nil || !strings.HasPrefix(err.Error(), "Expected PostgreSQL EXPLAIN") {
		t.Fatalf("got %v", err)
	}
}

func TestForeignKeyIndexNameKeepsUTF8Limit(t *testing.T) {
	name := strings.Repeat("é", 30)
	model, err := decodeSchemaModel(parse(t, `{"$map":[["public.`+name+`",{"schema":"public","name":"`+name+`","rowEstimate":500,
		"columns":[],"indexes":[],"foreignKeys":[{"name":"owner","columns":["account_owner"],"references":{"table":"public.customers","columns":["id"]}}]}]]}`))
	if err != nil {
		t.Fatal(err)
	}
	findings, err := postgresCatalogFindings(model, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 {
		t.Fatalf("got %d findings", len(findings))
	}
	if got, want := findings[0].String("suggestion"), `CREATE INDEX CONCURRENTLY "`+name+`_ac" ON "public"."`+name+`" ("account_owner");`; got != want {
		t.Fatalf("got %s", got)
	}
	if got := findings[0].String("contextualReason"); got != "Table has about 500 rows (estimated), below the 10,000-row threshold." {
		t.Fatalf("got %q", got)
	}
}

func TestMysqlUnusedIndexKeepsForeignKeyBacking(t *testing.T) {
	model, err := decodeSchemaModel(parse(t, `{"$map":[["shop.items",{"schema":"shop","name":"items","columns":[],
		"indexes":[{"name":"owner_idx","keys":[{"column":"owner_id"}],"unique":false,"primary":false,"method":"btree"},
		{"name":"sku_idx","keys":[{"column":"sku"}],"unique":false,"primary":false,"method":"btree"}],
		"foreignKeys":[{"name":"fk_owner","columns":["owner_id"],"references":{"table":"shop.owners","columns":["id"]}}]}]]}`))
	if err != nil {
		t.Fatal(err)
	}
	rows := recordRows(parse(t, `[{"schema_name":"shop","table_name":"items","index_name":"owner_idx"},{"schema_name":"shop","table_name":"items","index_name":"sku_idx"}]`))
	findings := mysqlCatalogFindings(model, rows, nil, nil)
	if len(findings) != 1 || !strings.Contains(findings[0].String("message"), "`sku_idx`") {
		t.Fatalf("got %s", findingsJSON(t, findings))
	}
	if got := findings[0].String("contextualReason"); !strings.Contains(got, "an unknown period") {
		t.Fatalf("got %q", got)
	}
}

func TestPlanFindingRequiresCandidateTable(t *testing.T) {
	for _, document := range []string{`null`, `{}`, `{"candidate":{"table":[]}}`} {
		if _, err := PlanFinding(parse(t, document)); err == nil {
			t.Fatalf("accepted invalid plan finding input %s", document)
		}
	}
}

func TestPlanFindingHypotheticalImpact(t *testing.T) {
	input, _ := asRecord(parse(t, `{"subject":"This query","location":{"file":"queries.sql","line":3},
		"candidate":{"table":{"schema":"public","name":"orders","rowEstimate":2400000},"columns":["customer_id"]},
		"hypothetical":{"before":48210.5,"after":8.44,"used":true}}`))
	finding, err := PlanFinding(input)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"file":"queries.sql","line":3,"ruleId":"db-missing-index","message":"This query plans a sequential scan of ` +
		"`public.orders`" + ` (about 2,400,000 rows, estimated) filtering on ` + "`customer_id`" + `. With a hypothetical ` +
		"`CREATE INDEX CONCURRENTLY \\\"orders_customer_id_idx\\\" ON \\\"public\\\".\\\"orders\\\" (\\\"customer_id\\\");`" + ` the planner switches to it (cost 48,211 -> 8, estimated by HypoPG). Add it.","suggestion":"CREATE INDEX CONCURRENTLY \"orders_customer_id_idx\" ON \"public\".\"orders\" (\"customer_id\");",` +
		`"impact":{"kind":"estimated","before":48211,"after":8,"unit":"planner cost","method":"HypoPG hypothetical index, planner cost estimate"}}`
	if got := findingsJSON(t, []*rule.Finding{finding}); got != "["+want+"]" {
		t.Fatalf("got %s", got)
	}
}

func TestUnusedMongoIndexRequiresZeroAcrossAllReadings(t *testing.T) {
	specs := []any{parse(t, `{"name":"status_1","key":{"status":1}}`)}
	const now = 30 * millisecondsPerDay // January 31, 1970.
	old := parse(t, `{"name":"status_1","accesses":{"ops":"0","since":0}}`)
	for _, invalid := range []string{`null`, `false`, `""`, `"  "`, `[]`, `1`} {
		other := parse(t, `{"name":"status_1","accesses":{"ops":`+invalid+`,"since":0}}`)
		for _, readings := range [][]any{{other}, {old, other}, {other, old}} {
			if got := unusedIndexFindings("shop.orders", "orders", readings, specs, now); len(got) != 0 {
				t.Fatalf("unexpected unused index for ops=%s: %s", invalid, findingsJSON(t, got))
			}
		}
	}
	for _, test := range []struct {
		since      string
		contextual bool
	}{{"0", false}, {"null", true}, {`"1970-01-30"`, true}} {
		second := parse(t, `{"name":"status_1","accesses":{"ops":0,"since":`+test.since+`}}`)
		got := unusedIndexFindings("shop.orders", "orders", []any{old, second}, specs, now)
		if len(got) != 1 {
			t.Fatalf("expected one finding, got %s", findingsJSON(t, got))
		}
		if _, contextual := got[0].Get("contextualReason"); contextual != test.contextual {
			t.Fatalf("wrong coverage for since=%s: %s", test.since, findingsJSON(t, got))
		}
	}
}

func TestMongoTranscriptKeepsRequestOrderAndMethod(t *testing.T) {
	gateway, err := newMongoGateway(parse(t, `{"transcript":[
		{"method":"command","args":[{"ping":1}],"response":null},
		{"method":"cursor","args":[{"ping":1}],"response":"cursor"},
		{"method":"command","args":[{"ping":1}],"response":"second"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		method string
		want   any
		found  bool
	}{{"cursor", "cursor", true}, {"command", nil, true}, {"command", "second", true}, {"command", nil, false}} {
		got, ok := gateway.take(test.method, `{"ping":1}`)
		if ok != test.found || got != test.want {
			t.Fatalf("%s got (%v, %v), want (%v, %v)", test.method, got, ok, test.want, test.found)
		}
	}
}

func TestInspectMongoReplaysTranscript(t *testing.T) {
	gateway, err := newMongoGateway(parse(t, `{"databaseName":"shop","transcript":[
		{"method":"command","args":[{"buildInfo":1}],"response":{"version":"8.0.4"}},
		{"method":"cursor","args":[{"listCollections":1,"nameOnly":true,"filter":{"type":"collection"},"cursor":{"batchSize":10000}}],"response":[{"name":"orders"},{"name":"system.views"}]},
		{"method":"cursor","args":[{"listIndexes":"orders","cursor":{"batchSize":10000}}],"response":[{"name":"_id_","key":{"_id":1}},{"name":"status_1","key":{"status":1}}]},
		{"method":"cursor","args":[{"aggregate":"orders","pipeline":[{"$indexStats":{}}],"cursor":{"batchSize":10000},"maxTimeMS":5000}],"response":[{"name":"status_1","accesses":{"ops":0,"since":{"$date":"2026-10-21T00:00:00.000Z"}}}]},
		{"method":"cursor","args":[{"aggregate":"orders","pipeline":[{"$collStats":{"storageStats":{}}}],"cursor":{"batchSize":10000},"maxTimeMS":5000}],"response":[]},
		{"method":"command","args":[{"profile":-1}],"response":{"was":1}},
		{"method":"cursor","args":[{"find":"system.profile","filter":{"planSummary":"COLLSCAN"},"projection":{"ns":1,"docsExamined":1,"nreturned":1},"sort":{"ts":-1},"limit":200,"batchSize":200,"maxTimeMS":5000}],"response":[{"ns":"shop.orders","docsExamined":"50000","nreturned":2}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	findings, err := inspectMongo(gateway, 1795132800000)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 {
		t.Fatalf("got %s", findingsJSON(t, findings))
	}
	if got := findings[0].String("message"); !strings.Contains(got, "in the 30 days since index statistics began") {
		t.Fatalf("got %q", got)
	}
	if _, gated := findings[0].Get("contextualReason"); gated {
		t.Fatal("30 days of statistics should not be contextual")
	}
	if got := findings[1].String("message"); !strings.HasPrefix(got, "1 profiled operations on `shop.orders`") || !strings.Contains(got, "up to 50,000 documents") {
		t.Fatalf("got %q", got)
	}
}
