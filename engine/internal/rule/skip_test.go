package rule

import (
	"slices"
	"testing"
)

func TestSkipLeavesUnrunOnlyEntriesThatReportNothingElse(t *testing.T) {
	previousEntries, previousAnalyzers, previousOrder := entries, analyzers, ordered
	t.Cleanup(func() {
		entries, analyzers, ordered = previousEntries, previousAnalyzers, previousOrder
	})
	entries = map[Hook]map[string]*Entry{}
	analyzers = map[string]*Analyzer{}
	ordered = nil
	const hook Hook = "test.file"
	names := []string{"module#skipped", "module#mixed", "module#feeder"}
	RegisterAnalyzer(Analyzer{Pillar: "test", Order: map[Hook][]string{hook: names}})
	rules := [][]string{{"hidden-a", "hidden-b"}, {"hidden-a", "shown"}, nil}
	for index, name := range names {
		entry := fileEntry(hook, name, "R-owner")
		entry.Rules, entry.Standalone = rules[index], true
		Register(entry)
	}
	if err := Verify(); err != nil {
		t.Fatal(err)
	}

	scan := &Scan{}
	scan.Skip([]string{"hidden-a", "hidden-b"})
	context := &Context{Scan: scan}
	var enabled, applies []string
	for _, entry := range Entries(hook) {
		if context.Enabled(entry) {
			enabled = append(enabled, entry.Name)
		}
		if context.Applies(entry) {
			applies = append(applies, entry.Name)
		}
	}
	if !slices.Equal(enabled, names[1:]) {
		t.Errorf("enabled entries = %v, want %v", enabled, names[1:])
	}
	if !slices.Equal(applies, names) {
		t.Errorf("a skipped entry must still apply for coverage decisions, applying entries = %v", applies)
	}

	findings := []*Finding{
		NewFinding("a.ts", 1, 1, "hidden-a", "m"),
		NewFinding("a.ts", 2, 1, "shown", "m"),
		NewFinding("a.ts", 3, 1, "hidden-b", "m"),
	}
	kept := scan.Allowed(findings)
	if len(kept) != 1 || kept[0].RuleID() != "shown" {
		t.Errorf("a skipped rule reported through a running entry must be dropped, kept %d findings", len(kept))
	}

	scan.Skip(nil)
	if scan.SkipRules != nil || scan.SkippedEntries != nil || len(scan.Allowed(findings)) != len(findings) {
		t.Error("an empty skip list must run and report every rule")
	}
}
