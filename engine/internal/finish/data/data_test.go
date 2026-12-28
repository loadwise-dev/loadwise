package data

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestSectionsMatchWholeFile compares the tables decoded section by section with one decode of the whole file.
func TestSectionsMatchWholeFile(t *testing.T) {
	var whole struct {
		Examples Examples `json:"examples"`
		Rules    Rules    `json:"rules"`
	}
	if err := json.Unmarshal(finishData, &whole); err != nil {
		t.Fatal(err)
	}
	if tables := Get(); !reflect.DeepEqual(tables.Examples, whole.Examples) || !reflect.DeepEqual(tables.Rules, whole.Rules) {
		t.Fatal("the tables differ from the generated file")
	}
	if len(whole.Examples.Distinct) == 0 || len(whole.Rules.ByRule) == 0 {
		t.Fatal("the generated file has no examples or rules")
	}
}

func BenchmarkDecodeTables(b *testing.B) {
	for b.Loop() {
		decodeTables()
	}
}
