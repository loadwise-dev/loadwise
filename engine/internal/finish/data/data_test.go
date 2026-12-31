package data

import "testing"

func TestTablesAreComposed(t *testing.T) {
	tables := Get()
	if len(tables.Examples.ExampleLanguages) == 0 || len(tables.Examples.Maintainability) == 0 || len(tables.Rules.ByRule) == 0 {
		t.Fatal("the tables are missing a language, a report example or a rule")
	}
}

func BenchmarkDecodeTables(b *testing.B) {
	for b.Loop() {
		decodeTables()
	}
}
