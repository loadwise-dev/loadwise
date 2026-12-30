package dbevidence

import "testing"

func TestMongoCatalogOrderAndThresholds(t *testing.T) {
	document := parse(t, `{"engine":"mongo","databaseName":"shop","now":604800000,"collections":[
		{"collection":"orders","specs":[
			{"name":"tenant","key":{"tenant":1}},
			{"name":"tenant_age","key":{"tenant":1,"age":-1}}
		],"indexStats":[{"name":"tenant","accesses":{"ops":"0","since":0}}]},
		{"collection":"users","specs":[{"name":"age","key":{"age":1}}],
		 "indexStats":[{"name":"age","accesses":{"ops":0,"since":null}}]}
	],"operations":[{"ns":"shop.orders","docsExamined":10000},{"ns":"users","docsExamined":9999}]}`)
	findings, err := InspectCatalog(document)
	if err != nil {
		t.Fatal(err)
	}
	expected := []struct {
		ruleID, target string
		contextual     bool
	}{
		{"db-unused-index", "shop.orders", false},
		{"db-duplicate-index", "shop.orders", false},
		{"db-unused-index", "shop.users", true},
		{"mongo-collection-scan-observed", "shop.orders", false},
		{"mongo-collection-scan-observed", "shop.users", true},
	}
	if len(findings) != len(expected) {
		t.Fatalf("got %d findings, want %d", len(findings), len(expected))
	}
	for index, want := range expected {
		got := findings[index]
		if got.RuleID() != want.ruleID || got.String("target") != want.target ||
			(got.String("contextualReason") != "") != want.contextual {
			t.Errorf("finding %d: got %v, want %v", index, got, want)
		}
	}
}

func TestMongoCatalogRejectsIncompleteInput(t *testing.T) {
	for _, input := range []string{
		`{"engine":"mongo","databaseName":"shop","now":1,"collections":[]}`,
		`{"engine":"mongo","databaseName":"shop","now":1,"collections":[{"collection":"orders"}],"operations":[]}`,
	} {
		if _, err := InspectCatalog(parse(t, input)); err == nil {
			t.Error("missing catalog input must not look like an empty report")
		}
	}
}
