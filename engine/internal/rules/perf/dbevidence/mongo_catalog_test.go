package dbevidence

import (
	"strings"
	"testing"
)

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

func TestMongoProfilePreservesMissingCounts(t *testing.T) {
	document := parse(t, `{"engine":"mongo","databaseName":"shop","now":1,"collections":[],"operations":[
		{"ns":"shop.zero","docsExamined":0,"nreturned":"0"},
		{"ns":"shop.absent"},
		{"ns":"shop.invalid","docsExamined":null,"nreturned":""},
		{"ns":"shop.partial","docsExamined":42,"nreturned":0},
		{"ns":"shop.partial","docsExamined":"unknown"},
		{"ns":"shop.large","docsExamined":"10000"},
		{"ns":"shop.large","nreturned":1}
	]}`)
	findings, err := InspectCatalog(document)
	if err != nil {
		t.Fatal(err)
	}
	expected := []struct {
		examined, returned, reason string
	}{
		{"examining up to 0 documents", "return up to 0", "below the 10,000-document threshold"},
		{"did not report documents examined", "did not report documents returned", "Incomplete profiler counts"},
		{"did not report documents examined", "did not report documents returned", "Incomplete profiler counts"},
		{"only recorded count for documents examined was 42", "only recorded count for documents returned was 0", "Incomplete profiler counts"},
		{"only recorded count for documents examined was 10,000", "only recorded count for documents returned was 1", ""},
	}
	if len(findings) != len(expected) {
		t.Fatalf("got %d findings, want %d", len(findings), len(expected))
	}
	for index, want := range expected {
		message := findings[index].String("message")
		reason := findings[index].String("contextualReason")
		if !strings.Contains(message, want.examined) || !strings.Contains(message, want.returned) ||
			(reason == "") != (want.reason == "") || !strings.Contains(reason, want.reason) {
			t.Errorf("operation group %d: %q, %q", index, message, reason)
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
