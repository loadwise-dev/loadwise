package editorserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

const poolTransfer = "async function transfer(pool) {\n  await pool.query('BEGIN');\n  await pool.query('COMMIT');\n}\n"

func poolReport(t *testing.T, root, file string, commitOnly bool, editSuffix string) []*publishedFinding {
	t.Helper()
	env := checkrun.StandaloneEnv(root)
	env.Dismissals = finish.NewDismissals(env, root)
	env.Dismissals.Editor = true
	registry := source.BuildersWith(env.SourceBuilderOptions())
	boundary := func(line int) *jsv.Object {
		finding := jsv.NewObject()
		for name, value := range reportedAt(file, line, 14, "pg-transaction-on-pool", "Use one checked-out connection.") {
			finding.Set(name, value)
		}
		return finding
	}
	report := jsv.NewObject()
	begin, commit := boundary(2), boundary(3)
	finish.SetFindings(report, []*jsv.Object{begin, commit})
	expanded := false
	outcome := env.FinishSourcePillar(finish.SourceRun{
		Pillar: "reliability", Result: report, IncludeContextual: &expanded,
		Settings:     finish.NewSettings(env, finish.SettingsInput{}),
		Output:       text.SourceOptions{Format: "json"},
		ChangedLines: commitOnly,
		FilterFindings: func(items []*jsv.Object) []*jsv.Object {
			if !commitOnly {
				return items
			}
			for _, item := range items {
				if item == commit {
					return []*jsv.Object{item}
				}
			}
			return nil
		},
		AttachFixes: func(findings []*jsv.Object) string {
			return sitefix.AttachSource(findings, env.Loader(), registry, sitefix.Options{})
		},
	})
	var payload struct{ Findings []map[string]any }
	if err := json.Unmarshal([]byte(outcome.Stdout), &payload); err != nil {
		t.Fatal(err)
	}
	if editSuffix != "" {
		fix := payload.Findings[0]["fix"].(map[string]any)
		edit := fix["changes"].([]any)[0].(map[string]any)
		edit["after"] = edit["after"].(string) + editSuffix
	}
	filename := filepath.Join(root, file)
	content, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	version := 1
	document := newDocument(filename, string(content), "", &version, false)
	entries := diagnosticsOf(root, "rel", "default", only(document), payload.Findings...)
	if outcome.Code != 1 || len(entries) != 1 || entries[0].anchor.fix == nil {
		t.Fatal("expected one transaction diagnostic with a fix")
	}
	return entries
}

func TestChangedPoolCommitOffersOnlyTransactionReview(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"orders.ts": poolTransfer})
	entries := poolReport(t, root, "orders.ts", true, "")
	if entries[0].diagnostic.Range.Start.Line != 2 || entries[0].diagnostic.RelatedInformation != nil {
		t.Fatal("expected only the selected COMMIT diagnostic")
	}
	workspace := diskWorkspace(root)
	uri := entries[0].uri
	actions := quickFixes(entries, entries, uri, workspace)
	if len(actions) != 1 || actions[0].Disabled != nil || actions[0].Edit != nil ||
		actions[0].Command == nil || actions[0].Command.Command != commandApplyFix ||
		!entries[0].anchor.fix.RequiresExplicitSelection {
		t.Fatal("a transaction spanning unchanged lines must require individual review")
	}
	if len(fixAllActions(entries, uri, workspace)) != 0 {
		t.Fatal("Fix All offered to rewrite the transaction")
	}
}

func TestPoolTransactionAcrossOverlappingReports(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "app")
	writeFiles(t, nested, map[string]string{"orders.ts": poolTransfer})
	begin := poolReport(t, nested, "orders.ts", false, "")[0]
	commit := poolReport(t, root, "app/orders.ts", true, "")[0]
	editor := &server{}
	reports := []*publishedFinding{begin, commit}
	entries := editor.visibleFindings(reports)
	if len(entries) != 1 || entries[0] != begin || begin.diagnostic.Range.Start.Line != 1 {
		t.Fatal("expected one diagnostic from the deeper report")
	}
	links := begin.diagnostic.RelatedInformation
	if links == nil || len(*links) != 1 || (*links)[0].Location != (locationLink{commit.uri, commit.diagnostic.Range}) {
		t.Fatal("missing link to the grouped COMMIT")
	}
	workspace := diskWorkspace(nested)
	params := &codeActionParams{Range: commit.diagnostic.Range}
	params.TextDocument.URI = begin.uri
	params.Context.Only = &[]string{quickFixKind, fixAllKind}
	actions := codeActions(entries, params, workspace, nested)
	if len(actions) != 1 || actions[0].Command == nil || actions[0].Command.Command != commandApplyFix ||
		actions[0].Edit != nil || !begin.anchor.fix.RequiresExplicitSelection {
		t.Fatal("expected only a review action at the linked COMMIT")
	}
	workspace.documentFor = func(_, _ string) *editorDocument {
		version := 2
		return newDocument(begin.filename, "// heading\n"+poolTransfer, "", &version, true)
	}
	shifted := textRange{position{3, 0}, position{3, 0}}
	if selected := entriesOnLines(entries, shifted, workspace, nested); len(selected) != 1 || selected[0].diagnostic.Range.Start.Line != 2 {
		t.Fatal("shifted COMMIT must select the shifted BEGIN for edit validation")
	}
	child := poolReport(t, nested, "orders.ts", true, "")[0]
	parent := poolReport(t, root, "app/orders.ts", false, "")[0]
	merged := editor.visibleFindings([]*publishedFinding{child, parent})
	if len(merged) != 1 || merged[0].anchor != child.anchor || merged[0].diagnostic.RelatedInformation == nil {
		t.Fatal("the child COMMIT should retain its own repair and link to the parent BEGIN")
	}
	locations := *merged[0].diagnostic.RelatedInformation
	if len(locations) != 1 || locations[0].Location.Range != begin.diagnostic.Range ||
		len(entriesOnLines(merged, begin.diagnostic.Range, diskWorkspace(nested), nested)) != 1 {
		t.Fatal("the parent BEGIN must navigate to the child repair")
	}
	if child.diagnostic.RelatedInformation != nil || len(child.pool.lines) != 0 {
		t.Fatal("removing the parent must not leave stale locations on the child")
	}
}

func TestLinkedCommitWithOtherDiagnostics(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"orders.ts": poolTransfer})
	begin := poolReport(t, root, "orders.ts", false, "")[0]
	commit := (*begin.diagnostic.RelatedInformation)[0].Location.Range
	entries := append([]*publishedFinding{begin}, publish(t, root, diskDocument,
		fixFinding("orders.ts", 3, "  await pool.query('COMMIT');", "  await pool.query(\"COMMIT\");", false),
		fixFinding("orders.ts", 4, "}", "};", false))...)
	workspace := diskWorkspace(root)
	params := &codeActionParams{Range: commit}
	params.TextDocument.URI = begin.uri
	warning := clientDiagnostic{Range: commit, Source: "typescript", Code: 6133}
	params.Context.Diagnostics = []clientDiagnostic{warning}
	actions := codeActions(entries, params, workspace, root)
	if len(actions) != 1 || actions[0].Command == nil || actions[0].Command.Command != commandApplyFix ||
		actions[0].Command.Arguments[0] != begin.anchor.fix || actions[0].Edit != nil {
		t.Fatal("only the linked transaction review should accompany an external warning")
	}
	for _, at := range []textRange{commit, begin.diagnostic.Range} {
		stale := clientDiagnostic{Source: begin.diagnostic.Source, Code: begin.diagnostic.Code, Range: at, Data: "stale"}
		params.Context.Diagnostics = []clientDiagnostic{warning, stale}
		if len(codeActions(entries, params, workspace, root)) != 0 {
			t.Fatal("a stale transaction identity must suppress the linked fallback")
		}
	}
	warning.Range = begin.diagnostic.Range
	params.Context.Diagnostics = []clientDiagnostic{warning}
	for _, at := range []textRange{commit, begin.diagnostic.Range} {
		params.Range = at
		if len(codeActions(entries, params, workspace, root)) != 0 {
			t.Fatal("unrelated diagnostics must not select a primary or off-range repair")
		}
	}
}

func TestPoolReviewIdentity(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "app")
	writeFiles(t, nested, map[string]string{"orders.ts": poolTransfer})
	child := poolReport(t, nested, "orders.ts", false, "")[0]
	parent := poolReport(t, root, "app/orders.ts", false, "\n")[0]
	editor := &server{}
	entries := editor.visibleFindings([]*publishedFinding{child, parent})
	if len(entries) != 2 || child.diagnostic.Data == parent.diagnostic.Data {
		t.Fatal("two repairs at one BEGIN need different identities")
	}
	workspace := diskWorkspace(nested)
	params := &codeActionParams{Range: child.diagnostic.Range}
	params.TextDocument.URI = child.uri
	params.Context.Only = &[]string{quickFixKind, fixAllKind}
	var titles []string
	for _, entry := range entries {
		issue := entry.diagnostic
		params.Context.Diagnostics = []clientDiagnostic{{Source: issue.Source, Code: issue.Code, Range: issue.Range, Message: issue.Message, Data: issue.Data}}
		actions := codeActions(entries, params, workspace, nested)
		if len(actions) != 1 || actions[0].Edit != nil || actions[0].Command == nil ||
			actions[0].Command.Command != commandApplyFix || actions[0].Command.Arguments[0] != entry.anchor.fix {
			t.Fatal("expected the selected repair alone, with manual review")
		}
		titles = append(titles, actions[0].Title)
	}
	if titles[0] == titles[1] || len(codeActions([]*publishedFinding{child}, params, workspace, nested)) != 0 {
		t.Fatal("the stale parent selection must not target the other root")
	}
	writeFiles(t, nested, map[string]string{"orders.ts": poolTransfer + "// changed\n"})
	reloaded := poolReport(t, root, "app/orders.ts", false, "\n")
	if len(codeActions(reloaded, params, workspace, nested)) != 0 {
		t.Fatal("the same edit with a different saved hash needs a fresh selection")
	}
}
