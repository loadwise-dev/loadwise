package editorserver

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFilteredPoolReviewFollowsParentLinkAfterTyping(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "app")
	writeFiles(t, nested, map[string]string{"orders.ts": poolTransfer})
	child := poolReport(t, nested, "orders.ts", true, "")[0]
	parent := poolReport(t, root, "app/orders.ts", false, "")[0]
	editor := &server{}
	merged := editor.visibleFindings([]*publishedFinding{child, parent})

	// After inserting a heading, BEGIN occupies the former COMMIT line.
	// The parent alone supplies this link to the child's filtered diagnostic.
	workspace := diskWorkspace(nested)
	buffer := "// heading\n" + poolTransfer
	version := 2
	workspace.documentFor = func(_, _ string) *editorDocument {
		return newDocument(child.filename, buffer, "", &version, true)
	}
	cursor := textRange{position{2, 0}, position{2, 0}}
	params := &codeActionParams{Range: cursor}
	params.TextDocument.URI = child.uri
	params.Context.Only = &[]string{quickFixKind}
	params.Context.Diagnostics = []clientDiagnostic{{Source: "typescript", Code: 6133, Range: cursor}}
	actions := codeActions(merged, params, workspace, nested)
	if len(actions) != 1 || actions[0].Disabled != nil || actions[0].Edit != nil ||
		actions[0].Command == nil || actions[0].Command.Command != commandApplyFix ||
		len(actions[0].Command.Arguments) != 1 || actions[0].Command.Arguments[0] != child.anchor.fix ||
		len(actions[0].Diagnostics) != 1 || actions[0].Diagnostics[0].Range.Start.Line != 3 {
		t.Fatal("linked BEGIN must offer the child's review at the live COMMIT")
	}
	filtered := editor.visibleFindings([]*publishedFinding{child})
	if len(codeActions(filtered, params, workspace, nested)) != 0 {
		t.Fatal("removing the parent must drop the link even at the old COMMIT position")
	}
	buffer = strings.Replace(buffer, "  await pool.query('COMMIT')", "  await save();\n  await pool.query('COMMIT')", 1)
	version++
	for _, action := range codeActions(merged, params, workspace, nested) {
		if action.Edit != nil || action.Command != nil {
			t.Fatal("the old transaction repair must not run after the transaction body changes")
		}
	}
}
