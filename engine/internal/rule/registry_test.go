package rule

import (
	"sync"
	"testing"
)

func fileEntry(hook Hook, name string, unit string) Entry {
	return Entry{Hook: hook, Name: name, Unit: unit, File: func(context *Context) {}}
}

func registersTwice(first Entry, second Entry) (panicked bool) {
	defer func() { panicked = recover() != nil }()
	Register(first)
	Register(second)
	return false
}

func TestTemplateEntryGivesWayToTheOwningUnit(t *testing.T) {
	cases := []struct {
		name   string
		hook   Hook
		first  string
		second string
	}{
		{"the template registers first", "test.template-first", "T-template", "R-owner"},
		{"the owning unit registers first", "test.owner-first", "R-owner", "T-template"},
	}
	for _, testCase := range cases {
		const entryName = "module#check"
		if registersTwice(fileEntry(testCase.hook, entryName, testCase.first), fileEntry(testCase.hook, entryName, testCase.second)) {
			t.Errorf("%s: registering panicked", testCase.name)
			continue
		}
		if unit := entries[testCase.hook][entryName].Unit; unit != "R-owner" {
			t.Errorf("%s: the entry belongs to %q, want the owning unit", testCase.name, unit)
		}
	}
}

func TestTwoEntriesOfTheSameStandingAreAnError(t *testing.T) {
	cases := []struct {
		name   string
		hook   Hook
		first  string
		second string
	}{
		{"two owning units", "test.two-owners", "R-one", "R-two"},
		{"two templates", "test.two-templates", "T-one", "T-two"},
	}
	for _, testCase := range cases {
		const entryName = "module#check"
		if !registersTwice(fileEntry(testCase.hook, entryName, testCase.first), fileEntry(testCase.hook, entryName, testCase.second)) {
			t.Errorf("%s: registering the same name twice did not panic", testCase.name)
		}
	}
}

func TestVerifyReusesPublishedDispatchTable(t *testing.T) {
	// Other registry tests deliberately register entries without an analyzer.
	previousEntries, previousAnalyzers, previousOrder := entries, analyzers, ordered
	t.Cleanup(func() {
		entries, analyzers, ordered = previousEntries, previousAnalyzers, previousOrder
	})
	entries = map[Hook]map[string]*Entry{}
	analyzers = map[string]*Analyzer{}
	ordered = nil
	const hook Hook = "test.file"
	const name = "module#check"
	RegisterAnalyzer(Analyzer{Pillar: "test", Order: map[Hook][]string{hook: {name}}})
	Register(fileEntry(hook, name, "R-owner"))
	if err := Verify(); err != nil {
		t.Fatal(err)
	}
	initial := Entries(hook)

	var scans sync.WaitGroup
	scans.Go(func() {
		if err := Verify(); err != nil {
			t.Error(err)
		}
	})
	active := Entries(hook)
	scans.Wait()
	next := Entries(hook)
	if len(initial) != 1 || len(active) != 1 || len(next) != 1 || &initial[0] != &active[0] || &initial[0] != &next[0] {
		t.Fatal("verification replaced the dispatch table during a scan")
	}
}

func TestFindingKeepsItsOwnUndefinedKeysOnTheWire(t *testing.T) {
	finding := NewFinding("a.ts", 1, 2, "rule-id", "message")
	finding.Set("contextualReason", Undefined).Set("details", NewObject().Set("kept", 1).Set("dropped", Undefined))
	encoded, err := finding.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	// The finding's own undefined key travels as a marker so Node can restore it in place; a nested one is left out,
	// as JSON.stringify leaves it out.
	const want = `{"file":"a.ts","line":1,"column":2,"ruleId":"rule-id","message":"message","contextualReason":{"$undefined":true},"details":{"kept":1}}`
	if string(encoded) != want {
		t.Errorf("finding on the wire:\n got %s\nwant %s", encoded, want)
	}
}
