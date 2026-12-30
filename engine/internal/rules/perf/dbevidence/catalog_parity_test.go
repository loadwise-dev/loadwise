package dbevidence

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestPlanFindingUsesMeasuredGain(t *testing.T) {
	for _, measurement := range []struct {
		after float64
		gain  bool
	}{
		{4.999, true},
		{5, false},
		{10, false},
	} {
		input, _ := asRecord(parse(t, fmt.Sprintf(`{"subject":"This query","location":{"file":"lookups.sql","line":9},
			"candidate":{"table":{"schema":"public","name":"orders","rowEstimate":2400000},"columns":["customer_id"]},
			"fix":"CREATE INDEX ...;","hypothetical":{"before":48210.5,"after":8.44,"used":true},
			"measured":{"kind":"measured","before":5,"after":%g,"unit":"ms","method":"median"}}`, measurement.after)))
		finding, err := planFinding(input)
		if err != nil {
			t.Fatal(err)
		}
		_, suggests := finding.Get("suggestion")
		if suggests != measurement.gain || (finding.RuleID() == "db-missing-index") != measurement.gain {
			t.Errorf("after %g: got %s, suggests=%t", measurement.after, finding.RuleID(), suggests)
		}
		if !measurement.gain && (finding.RuleID() != "db-slow-query-plan" ||
			!strings.Contains(finding.String("message"), "did not reduce the median execution time")) {
			t.Errorf("after %g: got %s", measurement.after, finding.String("message"))
		}
		impact, _ := finding.Get("impact")
		if !reflect.DeepEqual(impact, jsonValue(memberOf(input, "measured"))) || finding.String("file") != "lookups.sql" {
			t.Errorf("after %g: lost timing or location", measurement.after)
		}
	}
}

func TestIndexKeyDefaultsAndSemantics(t *testing.T) {
	column, sameColumn, empty := "status", "status", ""
	ascending, descending := "asc", "desc"
	left := indexKey{column: &column}
	if !sameIndexKey(left, indexKey{column: &sameColumn, direction: &ascending}) {
		t.Fatal("omitted direction should match explicit ascending order")
	}
	for _, right := range []indexKey{
		{expression: &column},
		{column: &column, direction: &descending},
		{column: &column, opclass: &empty},
		{column: &column, semantics: &empty},
	} {
		if sameIndexKey(left, right) {
			t.Errorf("unexpected key match: %+v", right)
		}
	}
}

func TestLimitRequiresOnePrimaryChild(t *testing.T) {
	const primary = `{"Node Type":"Index Scan","Actual Rows":10020,"Actual Loops":1}`
	const side = `{"Node Type":"Result","Parent Relationship":"SubPlan","Actual Rows":2,"Actual Loops":1}`
	const initPlan = `{"Node Type":"Result","Parent Relationship":"InitPlan","Actual Rows":1,"Actual Loops":1}`
	for _, test := range []struct {
		kind     string
		children []string
		want     int
	}{
		{"Limit", []string{primary}, 1},
		{"Limit", []string{side, primary, initPlan}, 1},
		{"Limit", []string{primary, primary}, 0},
		{"Limit", []string{side, initPlan}, 0},
		{"Append", []string{primary}, 0},
	} {
		plan := fmt.Sprintf(`{"Node Type":"%s","Actual Rows":20,"Actual Loops":1,"Plans":[%s]}`, test.kind, strings.Join(test.children, ","))
		got, err := inspectPostgres(parse(t, plan))
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Findings) != test.want || test.want > 0 && got.Findings[0].RuleID() != "pg-deep-offset" {
			t.Errorf("%s: got %s", test.kind, findingsJSON(t, got.Findings))
		}
	}
}
