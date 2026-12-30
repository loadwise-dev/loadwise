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

func TestRegisteringTheSameNameTwiceIsAnError(t *testing.T) {
	emptyRegistry(t)
	const hook Hook = "test.two-owners"
	const entryName = "module#check"
	if !registersTwice(fileEntry(hook, entryName, "R-one"), fileEntry(hook, entryName, "R-two")) {
		t.Error("registering the same name twice did not panic")
	}
}

func emptyRegistry(t *testing.T) {
	t.Helper()
	previousEntries, previousAnalyzers, previousOrder := entries, analyzers, ordered
	t.Cleanup(func() {
		entries, analyzers, ordered = previousEntries, previousAnalyzers, previousOrder
	})
	entries = map[Hook]map[string]*Entry{}
	analyzers = map[string]*Analyzer{}
	ordered = nil
}

func TestVerifyReusesPublishedDispatchTable(t *testing.T) {
	emptyRegistry(t)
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

func TestVerifyFailsOnATableThatListsANameTwice(t *testing.T) {
	emptyRegistry(t)
	const hook Hook = "test.twice"
	RegisterAnalyzer(Analyzer{Pillar: "test", Order: map[Hook][]string{hook: {"module#check", "module#check"}}})
	const want = `the order table of "test.twice" lists "module#check" twice`
	if err := Verify(); err == nil || err.Error() != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}

func TestVerifyRequiresOneAnalyzerPerHook(t *testing.T) {
	emptyRegistry(t)
	const name = "module#check"
	const hook Hook = "first.file"
	Register(fileEntry(hook, name, "R-first"))
	RegisterAnalyzer(Analyzer{Pillar: "first", Order: map[Hook][]string{hook: {name}}})
	RegisterAnalyzer(Analyzer{Pillar: "second", Order: map[Hook][]string{"second.file": {name}}})
	if err := Verify(); err != nil {
		t.Fatalf("distinct hooks: %v", err)
	}
	RegisterAnalyzer(Analyzer{Pillar: "third", Order: map[Hook][]string{hook: {name}}})
	const want = `more than one analyzer orders hook "first.file"`
	if err := Verify(); err == nil || err.Error() != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}
