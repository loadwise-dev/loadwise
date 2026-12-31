package editorserver

// test/editor/diagnostics-hover.test.ts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// savedProject writes one file and returns its document as the editor holds it, saved.
func savedProject(t *testing.T, file, text string) (string, *editorDocument) {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{file: text})
	version := 1
	return root, newDocument(filepath.Join(root, file), text, "", &version, false)
}

func changeOf(file string, line int, before, after string) map[string]any {
	return map[string]any{"file": file, "line": float64(line), "before": before, "after": after}
}

func fixedBy(reported map[string]any, changes ...any) map[string]any {
	reported["fix"] = map[string]any{"changes": changes}
	return reported
}

func topLines() textRange { return textRange{position{0, 0}, position{1, 0}} }

var typescriptBlock = regexp.MustCompile("(?s)```typescript\n(.*?)\n```")

func blocksOf(markdown string) (blocks []string) {
	for _, match := range typescriptBlock.FindAllStringSubmatch(markdown, -1) {
		blocks = append(blocks, match[1])
	}
	return blocks
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in %q", part, text)
		}
	}
}

func TestAManualFindingCannotReplaceTheAdvertisedTabFix(t *testing.T) {
	root, document := savedProject(t, "orders.ts", "lookup();")
	entries := diagnosticsOf(root, perfSource, "default", only(document), reportedAt("orders.ts", 1, 1, "manual", "Inspect the query."),
		fixedBy(reportedAt("orders.ts", 1, 1, "batch", "Batch the lookup."), changeOf("orders.ts", 1, "lookup();", "batch();")))
	row := recommendationRows(document, entries, root, true)[0]
	if row.Replacement != "batch();" || row.OtherFindings != 1 {
		t.Error(row)
	}
	if hints := inlayHints(document, entries, topLines(), root, true); hints[0].Label != "Tab to fix \u00b7 batch(); +1" {
		t.Error(hints[0].Label)
	}
}

func TestAProjectRecipeIsVisibleWithoutPromisingALineFix(t *testing.T) {
	source := "export type SubmissionSummary = string;"
	root, document := savedProject(t, "types.ts", source)
	reported := reportedAt("types.ts", 1, 13, "unused-export", "No scanned file imports this type.")
	reported["suggestedRecipe"], reported["fixable"] = "verified-private-types", false
	entries := diagnosticsOf(root, maintainabilitySource, "default", only(document), reported)
	const preview = "npx loadwise fix --all --recipe verified-private-types --dry-run"
	for _, tab := range []bool{true, false} {
		row := recommendationRows(document, entries, root, tab)[0]
		hints := inlayHints(document, entries, topLines(), root, tab)
		if row.Status != "Recipe" || row.Replacement != "" || !strings.Contains(strings.Join(row.Steps, " "), preview) ||
			!strings.HasPrefix(hints[0].Label, "Recipe \u00b7") {
			t.Error(tab, row, hints)
		}
	}
	markdown, _, found := hoverFor(document, entries, position{0, 13}, root)
	if !found || !strings.Contains(markdown, preview) || strings.Contains(markdown, "Manual fix") || strings.Contains(markdown, "Tab to fix") {
		t.Error(markdown)
	}
	reported["suggestedRecipe"] = "./local.cjs"
	unknown := diagnosticsOf(root, maintainabilitySource, "default", only(document), reported)
	if rows := recommendationRows(document, unknown, root, true); rows[0].Status != "Manual fix" {
		t.Error(rows)
	}
}

func TestIdenticalHoverTextCountsSeparatelyAndSharesASection(t *testing.T) {
	root, document := savedProject(t, "orders.ts", "lookup(); lookup();")
	entries := diagnosticsOf(root, perfSource, "default", only(document), reportedAt("orders.ts", 1, 1, "manual", "Inspect the query."),
		reportedAt("orders.ts", 1, 11, "manual", "Inspect the query."))
	row := recommendationRows(document, entries, root, false)[0]
	if row.OtherFindings != 1 || !slices.Equal(row.RuleIDs, []string{"manual"}) {
		t.Error(row)
	}
	both := inlayHints(document, entries, topLines(), root, false)
	one := inlayHints(document, entries[:1], topLines(), root, false)
	if !strings.HasSuffix(both[0].Label, "+1") || both[0].Tooltip != one[0].Tooltip {
		t.Error(both[0], one[0])
	}
}

func TestAMixedEndingBufferHidesOnlyTheExactEditAndDropsTheBulkLens(t *testing.T) {
	source := "first();\r\nsecond();\nthird();"
	root, saved := savedProject(t, "orders.ts", source)
	findings := []map[string]any{}
	for index, before := range []string{"first();", "second();"} {
		findings = append(findings, fixedBy(reportedAt("orders.ts", index+1, 1, "batch", "Batch this call."),
			changeOf("orders.ts", index+1, before, strings.ToUpper(before))))
	}
	entries := diagnosticsOf(root, perfSource, "default", only(saved), findings...)
	dirty := func(text string) *editorDocument {
		version := 2
		return newDocument(saved.filename, text, "", &version, true)
	}
	applied := func(entry int, text string) bool {
		return findingFixIsApplied(editFixer{}, entries[entry], dirty(text))
	}
	edited := strings.Replace(source, "first", "FIRST", 1)
	second := strings.Replace(source, "second", "SECOND", 1)
	if !applied(0, edited) || applied(0, strings.Replace(edited, "third", "other", 1)) || !applied(1, second) ||
		applied(1, strings.Replace(second, "first", "other", 1)) || applied(1, strings.Replace(second, "\r\n", "\n", 1)) {
		t.Error("only the exact edit counts as applied")
	}
	titles := []string{}
	for _, lens := range codeLenses(entries, entries[0].uri, dirty(edited), root) {
		titles = append(titles, lens.Command.Title)
	}
	if !slices.Equal(titles, []string{"Apply fix: batch", "Dismiss"}) {
		t.Error(titles)
	}
}

func TestHoverEndingNormalizationAnnouncesNoWrapping(t *testing.T) {
	markdown := hoverMarkdown("typescript", &anchor{ruleID: "batch", message: "Batch."}, "", nil,
		&comparison{kind: "source", before: "\tfirst();\r\n\tsecond();", after: "\tbatch();"})
	if markdown == "" || strings.Contains(markdown, "Code wraps for display") {
		t.Error(markdown)
	}
}

func TestAWrappedHoverShowsEveryLineAndKeepsTheExactEdit(t *testing.T) {
	before := "load(" + strings.Repeat("x", 420) + ");"
	rows := []string{}
	for row := range 20 {
		rows = append(rows, "loadOnce("+strings.Repeat("y", 420)+strconv.Itoa(row)+");")
	}
	after := strings.Join(rows, "\n")
	root, document := savedProject(t, "orders.ts", before)
	reported := reportedAt("orders.ts", 1, 1, "array-repeated-membership",
		"Repeated work. A follow-up sentence belongs in hover, including [literal formatting].")
	reported["fix"] = map[string]any{"changes": []any{changeOf("orders.ts", 1, before, after)},
		"note": "Keep the original result and review the following call sites.", "requiresReview": true}
	entries := diagnosticsOf(root, perfSource, "default", only(document), reported)
	if entries[0].diagnostic.Message != "Repeated work." {
		t.Error(entries[0].diagnostic.Message)
	}
	markdown, _, _ := hoverFor(document, entries, position{0, 1}, root)
	contains(t, markdown, "**Why this was flagged**", "sentence belongs in hover", `\[literal formatting\]`,
		"**What to change**", "**Suggested replacement**", "Code wraps for display", "Keep the original result",
		"Review this change and apply it individually", "Use the Apply fix code action")
	blocks := blocksOf(markdown)
	if len(blocks) != 2 {
		t.Fatal(len(blocks))
	}
	for _, block := range blocks {
		for _, line := range strings.Split(block, "\n") {
			if jskit.Length(line) > 80 {
				t.Error("a preview line is too wide", line)
			}
		}
	}
	shown := strings.Split(blocks[1], "\n")
	if strings.ReplaceAll(blocks[0], "\n", "") != before || strings.Join(shown, "") != strings.ReplaceAll(after, "\n", "") || len(shown) <= 20 {
		t.Error("the preview lost code")
	}
	workspace := &fixWorkspace{fixer: editFixer{}, rootFor: func(string) string { return root },
		documentFor: func(string, string) *editorDocument { return document },
		snapshotText: func(_ string, _ int, diskFile string) (string, bool) {
			content, err := os.ReadFile(diskFile)
			return string(content), err == nil
		},
		uriFor: fileURI}
	planned, problem := fixEditOf(entries[0].anchor.fix, workspace, -1)
	if problem != "" || planned == nil {
		t.Fatal(problem)
	}
	encoded, err := jsonMarshal(planned.edit)
	var edit workspaceEditValue
	if err != nil || json.Unmarshal(encoded, &edit) != nil || edit.Changes[fileURI(document.filename)][0].NewText != after {
		t.Error("the edit changed", err, string(encoded))
	}
}

func TestAReportSuggestionStaysWhenARefreshedHoverHasNoComparison(t *testing.T) {
	code := "lookup();"
	root, saved := savedProject(t, "orders.ts", code)
	reported := reportedAt("orders.ts", 1, 1, "manual-review-only", "This lookup depends on the caller. Inspect its contract first.")
	reported["suggestion"] = "Batch the lookup only after confirming that caller order is stable."
	entries := diagnosticsOf(root, perfSource, "default", only(saved), reported)
	version := 2
	dirty := newDocument(saved.filename, code+"\n// Work in progress", "", &version, true)
	markdown, _, _ := hoverFor(dirty, entries, position{0, 1}, root)
	contains(t, markdown, "**What to change**", "Batch the lookup only after confirming that caller order is stable",
		"_Manual fix \u2014 no one-click autofix is available for this finding._")
	if regexp.MustCompile(`(?:Suggested|Illustrative) replacement|Apply fix`).MatchString(markdown) {
		t.Error(markdown)
	}
}

func TestALongIndexRecommendationIsSentInFullAtTheLineEnd(t *testing.T) {
	before, editedLine := "  status: string;", "@Entity('orders')"
	after := "  @Index('school_admin_invitations_status_email_expiration_idx', ['status', 'email', 'expiresAt'])"
	trimmed := strings.TrimSpace(after)
	root, document := savedProject(t, "orders.ts", before+"\n"+editedLine)
	reported := fixedBy(reportedAt("orders.ts", 1, 3, "index-missing-filter", "Add an index for this filter."),
		changeOf("orders.ts", 2, editedLine, trimmed+"\n"+editedLine))
	reported["suggestion"] = trimmed
	entries := diagnosticsOf(root, perfSource, "default", only(document), reported)
	hint := inlayHints(document, entries, textRange{position{0, 0}, position{0, len(before)}}, root, false)[0]
	if hint.Label != "Quick Fix \u00b7 "+trimmed || hint.Position != (position{0, len(before)}) {
		t.Error(hint.Label, hint.Position)
	}
	_, shown, _ := strings.Cut(hint.Tooltip.Value, "**Suggested replacement**")
	if blocks := blocksOf(shown); len(blocks) == 0 || strings.ReplaceAll(blocks[0], "\n", "") != trimmed+editedLine {
		t.Error(shown)
	}
}

func TestHoverKeepsWhitespaceOnlyFixBlocks(t *testing.T) {
	before, after := "   \n\t", "  \n   "
	root, document := savedProject(t, "blank.ts", before)
	entries := diagnosticsOf(root, maintainabilitySource, "default", only(document),
		fixedBy(reportedAt("blank.ts", 1, 1, "whitespace-test", "Normalize blank lines."), changeOf("blank.ts", 1, before, after)))
	markdown, _, _ := hoverFor(document, entries, position{0, 0}, root)
	if blocks := blocksOf(markdown); !slices.Equal(blocks, []string{strings.ReplaceAll(before, "\t", "    "), after}) {
		t.Errorf("%q", blocks)
	}
}

func TestDismissingTheFolderItselfWritesNothing(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"a.ts": "const a = 1;\n"})
	s, recorded, folder := openServer(t, root)
	go s.loop.run()
	defer s.loop.stop()
	s.dismiss(map[string]any{"file": root, "ruleId": "test-rule", "lineText": "const a = 1;"})
	s.loop.do(func() {
		folder.dismissals.reload()
		if len(folder.dismissals.current) != 0 || len(recorded.sent(t)) != 0 {
			t.Error("the folder was dismissed")
		}
	})
	if _, err := os.Stat(filepath.Join(root, ".loadwise")); !os.IsNotExist(err) {
		t.Error("a dismissal file was written", err)
	}
}
