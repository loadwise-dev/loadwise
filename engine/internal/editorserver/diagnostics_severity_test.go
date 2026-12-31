package editorserver

// test/editor/diagnostics-parity.test.ts

import (
	"path/filepath"
	"slices"
	"testing"
)

const lookupFile, lookupText = "orders.ts", "lookup();"

func lookupFinding(members map[string]any) map[string]any {
	made := reportedAt(lookupFile, 1, 1, "lookup", "Batch the lookup.")
	for name, value := range members {
		made[name] = value
	}
	return made
}

func lookupChange() []any {
	return []any{map[string]any{"file": lookupFile, "line": float64(1), "before": lookupText, "after": "batch();"}}
}

func lookupProject(t *testing.T) (string, *editorDocument) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{lookupFile: lookupText})
	version := 1
	return root, newDocument(filepath.Join(root, lookupFile), lookupText, "", &version, false)
}

func TestContextualNotesYieldToContractsLevelsAndOverrides(t *testing.T) {
	root, document := lookupProject(t)
	note := lookupFinding(map[string]any{"contextualReason": "The caller may limit the result."})
	with := func(name string, value any, base map[string]any) map[string]any {
		made := map[string]any{name: value}
		for key, kept := range base {
			if _, set := made[key]; !set {
				made[key] = kept
			}
		}
		return made
	}
	contract := with("ruleId", "folder-boundary", note)
	findings := []map[string]any{lookupFinding(nil), note, contract, with("level", "error", note), with("level", "warn", contract)}
	severities := func(setting string) []int {
		made := []int{}
		for _, entry := range diagnosticsOf(root, maintainabilitySource, setting, only(document), findings...) {
			made = append(made, entry.diagnostic.Severity)
		}
		return made
	}
	want := []int{severityWarning, severityInformation, severityError, severityError, severityWarning}
	if got := severities("default"); !slices.Equal(got, want) {
		t.Error(got)
	}
	if got := severities("hint"); !slices.Equal(got, []int{severityHint, severityHint, severityHint, severityHint, severityHint}) {
		t.Error(got)
	}
}

func TestUnsafeEditsRequireReviewWithoutExplicitSelection(t *testing.T) {
	root, document := lookupProject(t)
	for _, requiresReview := range []any{true, nil} {
		fix := map[string]any{"changes": lookupChange(), "safety": "unsafe"}
		if requiresReview != nil {
			fix["requiresReview"] = requiresReview
		}
		entries := diagnosticsOf(root, perfSource, "default", only(document), lookupFinding(map[string]any{"fix": fix}))
		tab := recommendationRows(document, entries, root, true)
		plain := recommendationRows(document, entries, root, false)
		lenses := codeLenses(entries, entries[0].uri, document, root)
		if tab[0].Status != "Tab to review" || plain[0].Status != "Review fix" || lenses[0].Command.Title != "Review fix: lookup" {
			t.Error(requiresReview, tab, plain, lenses)
		}
		if eligible, review := bulkFixesFor(entries); len(eligible) != 0 || review != 1 {
			t.Error("bulk", eligible, review)
		}
	}
}

func TestANonFixableFindingNeverExposesAStaleEdit(t *testing.T) {
	root, document := lookupProject(t)
	entries := diagnosticsOf(root, perfSource, "default", only(document),
		lookupFinding(map[string]any{"fixable": false, "fix": map[string]any{"changes": lookupChange(), "safety": "safe"}}))
	if entries[0].anchor.fix != nil || recommendationRows(document, entries, root, true)[0].Status != "Manual fix" ||
		len(codeLenses(entries, entries[0].uri, document, root)) != 0 {
		t.Error(entries[0].anchor.fix)
	}
	if eligible, review := bulkFixesFor(entries); len(eligible) != 0 || review != 0 {
		t.Error("bulk", eligible, review)
	}
}
