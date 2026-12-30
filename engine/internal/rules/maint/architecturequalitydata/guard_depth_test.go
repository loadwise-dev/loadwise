package architecturequalitydata

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestResultMapShadowing(t *testing.T) {
	for _, test := range []struct {
		name, middleLoop string
		contextual       bool
	}{
		{"loop variable", "for (const titles of page) { const batch = titles.items", false},
		{"destructured alias", "for (const {target: titles, batch} of page) {", false},
		{"block local", "for (const batch of page) { const titles = batch.store", false},
		{"unrelated block", "for (const batch of page) { { const titles = batch.store }", true},
		{"destructured property", "for (const {titles: batch} of page) {", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := `function collect(pages) {
				const titles = new Map()
				for (const page of pages) {
					` + test.middleLoop + `
						for (const item of batch) {
							if (item.title) titles.set(item.id, item.title)
						}
					}
				}
				return titles
			}`
			source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
			findings := AnalyzeFunctions(source, "a.ts", nil)
			if len(findings) != 1 || findings[0].RuleID() != "deep-control-flow" {
				t.Fatalf("expected one depth finding, got %d", len(findings))
			}
			if got := findings[0].String("contextualReason") != ""; got != test.contextual {
				t.Fatalf("contextual = %t, want %t", got, test.contextual)
			}
		})
	}
}

func assertDepthContext(t *testing.T, text string, configured, contextual bool) {
	t.Helper()
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
	var limits *FunctionLimits
	if configured {
		maxDepth := 3
		limits = &FunctionLimits{MaxDepth: &maxDepth}
	}
	findings := AnalyzeFunctions(source, "a.ts", limits)
	if len(findings) != 1 || findings[0].RuleID() != "deep-control-flow" {
		t.Fatalf("expected one depth finding, got %d", len(findings))
	}
	finding := findings[0]
	if reason := finding.String("contextualReason"); (reason != "") != contextual {
		t.Fatalf("unexpected context %q", reason)
	}
	if contextual && (strings.Contains(finding.String("message"), "Invert") || strings.Contains(finding.String("suggestion"), "Extract")) {
		t.Fatal("trivial traversal still recommends guard inversion or extraction")
	}
}

func TestDepthInTraversal(t *testing.T) {
	const projection = "if (item.title) titles.set(item.id, item.title)"
	const exit = "if (distance * distance > limit) break group"
	for _, test := range []struct {
		name, leaf             string
		configured, contextual bool
	}{
		{"projection", projection, false, true},
		{"block", "if (item.title) { titles.set(item.id, item.title) }", false, true},
		{"labelled break", "let distance = xs[index] - origin; distance = distance < 0 ? 0 : distance; " + exit, false, true},
		{"custom depth", projection, true, false},
		{"unrelated field", "if (item.active) titles.set(item.id, item.title)", false, false},
		{"unrelated receiver", "if (item.title) remote.set(item.id, item.title)", false, false},
		{"transformation", "if (item.title) titles.set(item.id, clean(item.title))", false, false},
		{"unrelated work", projection + "; write(item)", false, false},
		{"second decision", "if (item.skip) continue; " + exit, false, false},
		{"other path", exit + "; else save(item)", false, false},
		{"branch effects", "if (item.bad) { log(item); break group }", false, false},
		{"call condition", "if (check(item)) break group", false, false},
		{"call before test", "const distance = update(item); " + exit, false, false},
		{"nonlocal write", "distance = xs[index]; " + exit, false, false},
		{"early return", "if (item.bad) return false", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := `function collect(pages) {
				if (!pages) return
				const titles = new Map<number, string>()
				for (const page of pages) {
					group: for (const batch of page) {
						for (const item of batch) { ` + test.leaf + ` }
					}
				}
				return titles
			}`
			assertDepthContext(t, text, test.configured, test.contextual)
		})
	}
}

func TestDepthInGuardedCollection(t *testing.T) {
	const project = "if (!matches(item)) continue; rows.push({ page, item });"
	for _, test := range []struct {
		name, leaf             string
		configured, contextual bool
	}{
		{"guarded projection", project, false, true},
		{"guarded element", "if (item.skip) { continue; } rows.push(item);", false, true},
		{"configured limit", project, true, false},
		{"other receiver", "if (item.skip) continue; external.push(item);", false, false},
		{"transform", "if (item.skip) continue; rows.push(map(item));", false, false},
		{"extra work", project + " log(item);", false, false},
		{"shadowed", "const rows = sink; " + project, false, false},
		{"labelled exit", "if (item.skip) continue pagesLoop; rows.push(item);", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := `function collect(pages) {
				const rows = [];
				pagesLoop: for (const page of pages) {
					for (const batch of page) {
						for (const item of batch) { ` + test.leaf + ` }
					}
				}
				return rows;
			}`
			assertDepthContext(t, text, test.configured, test.contextual)
		})
	}
}
