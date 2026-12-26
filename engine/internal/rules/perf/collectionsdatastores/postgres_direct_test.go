package collectionsdatastores

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestPostgresDirectReceiverIsScopedToTheCallContext(t *testing.T) {
	file := parseSource("source['query'](statement); ledger.query(sql);")
	policy := map[string]json.RawMessage{
		"isPackageType": json.RawMessage(`"clientOrLookupIsPg"`),
		"callIndex":     json.RawMessage("1"),
	}
	for _, lookup := range []bool{true, false} {
		context := rule.NewContext(nil, nil, file, "performance")
		policy["lookupIsPg"], _ = json.Marshal(lookup)
		calls, err := postgresDirectCalls(context, policy)
		if err != nil || len(calls) != 1 || context.NodeText(calls[0]) != "ledger.query(sql)" {
			t.Fatalf("indexed calls %v, err %v", calls, err)
		}
		client := expressionOf(queryMember(calls[0]))
		other := expressionOf(queryMember(file.Statements.Nodes[0].Expression()))
		if !isPackageType(context, client, nil, nil) || isPackageType(context, other, nil, nil) != lookup {
			t.Fatalf("wrong receiver classification for lookup %v", lookup)
		}
	}
}

func TestPostgresDirectRejectsAbsentQuery(t *testing.T) {
	context := rule.NewContext(nil, nil, parseSource("record(sql);"), "performance")
	for _, index := range []string{"0", "1", "-1"} {
		_, err := postgresDirectCalls(context, map[string]json.RawMessage{
			"isPackageType": json.RawMessage(`"clientOrLookupIsPg"`),
			"callIndex":     json.RawMessage(index),
			"lookupIsPg":    json.RawMessage("false"),
		})
		if err == nil {
			t.Errorf("accepted non-query call index %s", index)
		}
	}
}
