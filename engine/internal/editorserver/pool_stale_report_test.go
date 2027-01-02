package editorserver

import (
	"path/filepath"
	"testing"
)

func TestPoolReviewPrefersCurrentSavedReport(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "app")
	writeFiles(t, nested, map[string]string{"orders.ts": poolTransfer})
	oldParent := poolReport(t, root, "app/orders.ts", false, "")[0]
	oldChild := poolReport(t, nested, "orders.ts", false, "")[0]

	// A save outside the checkout changes the snapshot without changing the repair.
	const saved = poolTransfer + "// unrelated comment\n"
	writeFiles(t, nested, map[string]string{"orders.ts": saved})
	child := poolReport(t, nested, "orders.ts", false, "")[0]
	parent := poolReport(t, root, "app/orders.ts", false, "")[0]
	uri := child.uri
	editor := &server{
		documents:     map[string]*openDocument{uri: {uri: uri, languageID: "typescript", text: saved, version: 2}},
		openURIs:      map[string][]string{fileKey(child.filename): {uri}},
		savedVersions: map[string]int{uri: 2},
	}
	workspace := diskWorkspace(nested)
	check := func(reports []*publishedFinding, current, stale *publishedFinding) {
		t.Helper()
		visible := editor.visibleFindings(reports)
		if len(visible) != 1 || visible[0].diagnostic.Data != current.diagnostic.Data {
			t.Errorf("expected one current review, got %d diagnostics", len(visible))
		}
		actionsFor := func(issue diagnostic) []codeAction {
			params := &codeActionParams{Range: issue.Range}
			params.TextDocument.URI = uri
			params.Context.Diagnostics = []clientDiagnostic{{
				Source: issue.Source, Code: issue.Code, Message: issue.Message, Range: issue.Range, Data: issue.Data,
			}}
			return codeActions(visible, params, workspace, nested)
		}
		if len(actionsFor(stale.diagnostic)) != 0 {
			t.Error("a stale diagnostic must not select a review")
		}
		actions := actionsFor(current.diagnostic)
		if len(actions) != 1 || actions[0].Disabled != nil || actions[0].Edit != nil ||
			actions[0].Command == nil || actions[0].Command.Command != commandApplyFix ||
			len(actions[0].Command.Arguments) != 1 || actions[0].Command.Arguments[0] != current.anchor.fix {
			t.Error("expected the current checkout review only")
		}
	}
	check([]*publishedFinding{child, oldParent}, child, oldParent)
	check([]*publishedFinding{oldChild, parent}, parent, oldChild)

	if visible := editor.visibleFindings([]*publishedFinding{oldParent}); len(visible) != 1 || visible[0] != oldParent {
		t.Error("a single report must remain visible during refresh")
	}
	editor.documents[uri].text = poolTransfer
	if visible := editor.visibleFindings([]*publishedFinding{oldChild, parent}); len(visible) != 1 || visible[0] != parent {
		t.Error("a disk save before the editor notification must prefer the new report")
	}
	editor.documents[uri].text = saved
	closed := &server{}
	if visible := closed.visibleFindings([]*publishedFinding{oldParent, child}); len(visible) != 1 || visible[0] != child {
		t.Error("a closed file must use the saved version on disk")
	}

	alternative := poolReport(t, root, "app/orders.ts", false, "\n")[0]
	if len(editor.visibleFindings([]*publishedFinding{oldChild, alternative})) != 2 {
		t.Error("different repairs from different snapshots must remain separate")
	}
	if len(editor.visibleFindings([]*publishedFinding{child, alternative})) != 2 {
		t.Error("different repairs on the current snapshot must remain separate")
	}
}
