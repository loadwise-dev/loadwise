package editorserver

import "testing"

func TestPoolReviewAcrossTransactionBoundaries(t *testing.T) {
	const file = "orders.ts"
	const block = "await pool.query('BEGIN');\nawait pool.query('COMMIT');"
	root, document := savedProject(t, file, block+"\n"+block+"\n")
	workspace := diskWorkspace(root)
	transaction := func(line int, commitPrimary bool, after string) map[string]any {
		primary, sibling := line, line+1
		if commitPrimary {
			primary, sibling = sibling, primary
		}
		issue := reportedAt(file, primary, 12, "pg-transaction-on-pool", "Use one checked-out connection.")
		issue["related"] = []any{reportedAt(file, sibling, 12, "", "")}
		issue["fix"] = map[string]any{"safety": "unsafe", "changes": []any{changeOf(file, line, block, after)}}
		return issue
	}
	for _, commitPrimary := range []bool{false, true} {
		entries := diagnosticsOf(root, "rel", "default", only(document),
			transaction(1, commitPrimary, "await transferA();"), transaction(3, commitPrimary, "await transferB();"))
		if len(entries) != 2 {
			t.Fatal("expected two transaction reviews")
		}
		direct := entries[1]
		if commitPrimary {
			direct = entries[0]
		}
		issue := direct.diagnostic
		reported := clientDiagnostic{Source: issue.Source, Code: issue.Code, Message: issue.Message, Range: issue.Range, Data: issue.Data}
		params := &codeActionParams{Range: textRange{position{1, 0}, position{2, 23}}}
		params.TextDocument.URI = direct.uri
		params.Context.Only = &[]string{quickFixKind, fixAllKind}
		params.Context.Diagnostics = []clientDiagnostic{reported}
		expectReviews := func(want ...*publishedFinding) {
			t.Helper()
			actions := codeActions(entries, params, workspace, root)
			if len(actions) != len(want) {
				t.Fatalf("commit primary %v, range %v: got %d actions, want %d", commitPrimary, params.Range, len(actions), len(want))
			}
			remaining := map[any]bool{}
			for _, entry := range want {
				remaining[entry.anchor.fix] = true
			}
			for _, action := range actions {
				if action.Command == nil || action.Command.Command != commandApplyFix || action.Edit != nil ||
					len(action.Command.Arguments) != 1 || !remaining[action.Command.Arguments[0]] {
					t.Fatal("expected one separate manual review for each selected checkout")
				}
				delete(remaining, action.Command.Arguments[0])
			}
		}
		expectReviews(entries...)
		params.Range.End.Character = 0
		expectReviews(entries[0])
		params.Range.End.Character = 23
		stale := reported
		stale.Data = "stale"
		params.Context.Diagnostics = []clientDiagnostic{reported, stale}
		expectReviews(direct)
		params.Context.Diagnostics = []clientDiagnostic{stale}
		expectReviews()

		alternative := transaction(direct.anchor.fix.Changes[0].Line, commitPrimary, "await alternative();")
		entries = append(entries, diagnosticsOf(root, "rel", "default", only(document), alternative)...)
		reported.Data = nil
		params.Context.Diagnostics = []clientDiagnostic{reported}
		expectReviews()
	}
}
