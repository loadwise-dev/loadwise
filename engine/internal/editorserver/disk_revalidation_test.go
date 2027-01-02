package editorserver

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestUnchangedNotificationReusesCleanSnapshot(t *testing.T) {
	const name, contents = "orders.ts", "one();"
	editor, _, folder := fixture(t, map[string]string{name: contents})
	filename := filepath.Join(folder.root, name)
	open := showUnsaved(editor, folder, name, contents, 1)
	editor.savedVersions[open.uri] = open.version
	initial := editor.documentFor(filename, filename)
	editor.recheckOpenBuffers(fileKey(filename))
	if got := editor.documentFor(filename, filename); got != initial || open.diskChanged || open.reloadText != nil {
		t.Fatal("unchanged notification discarded the clean snapshot")
	}
	// A second read before another event must not probe the disk again.
	if got := editor.documentFor(filename, filepath.Join(folder.root, "missing.ts")); got != initial {
		t.Fatal("clean snapshot was revalidated twice")
	}
}

func TestRevalidateOpenBufferAfterExternalChange(t *testing.T) {
	for _, scenario := range []string{"watcher first", "reload first", "workspace restored", "unmappable buffer"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			const original = "one();\ntwo();\n"
			updated := "// header\n" + original
			if scenario == "unmappable buffer" {
				updated = "three();\nfour();\n"
			}
			const name = "orders.ts"
			writeFiles(t, root, map[string]string{name: original})
			filename := filepath.Join(root, name)
			editor, _ := noticeServer()
			workspace := workspaceFolder{URI: fileURI(root), Name: "shop"}
			add := func() *folderState {
				editor.addFolder(workspace)
				folder := editor.folders[0]
				folder.session.stopTimer()
				return folder
			}
			folder := add()
			defer func() { folder.session.dispose() }()
			open := showUnsaved(editor, folder, name, original, 1)
			editor.savedVersions[open.uri] = open.version
			if editor.documentFor(filename, filename).isDirty {
				t.Fatal("initial buffer should be clean")
			}
			if scenario == "workspace restored" {
				editor.removeFolder(workspace)
			}
			writeFiles(t, root, map[string]string{name: updated})
			changeText := func(text string) {
				t.Helper()
				raw, err := json.Marshal(map[string]any{
					"textDocument":   map[string]any{"uri": open.uri, "version": open.version + 1},
					"contentChanges": []any{map[string]any{"text": text}},
				})
				if err != nil {
					t.Fatal(err)
				}
				editor.notification("textDocument/didChange", raw)
			}
			if scenario == "reload first" {
				changeText(updated)
				editor.documentFor(filename, filename)
			}
			if scenario == "workspace restored" {
				folder = add()
			} else {
				raw, err := json.Marshal(map[string]any{"changes": []any{map[string]any{"uri": open.uri, "type": fileChanged}}})
				if err != nil {
					t.Fatal(err)
				}
				editor.notification("workspace/didChangeWatchedFiles", raw)
				folder.session.stopTimer()
			}
			folder.session.reportList = []*checkerReport{report(perfSource, awaitAt(name, 2))}
			editor.republish(folder)
			if scenario != "reload first" {
				if !editor.documentFor(filename, filename).isDirty {
					t.Fatal("old buffer still marked clean")
				}
				if scenario == "unmappable buffer" {
					if len(folder.entries) != 0 {
						t.Fatal("expected all findings to be hidden before reload")
					}
				} else if len(folder.entries) != 1 || folder.entries[0].diagnostic.Range.Start.Line != 0 {
					t.Fatal("disk line two must map to the first line of the previous buffer")
				}
				cached := folder.built[0]
				changeText(original + "// typing")
				if folder.built[0] != cached {
					t.Fatal("an unrelated keystroke rebuilt the diagnostics")
				}
				changeText(updated)
			}
			document := editor.documentFor(filename, filename)
			if document.isDirty || open.diskChanged || open.reloadText != nil {
				t.Fatal("matching reloaded buffer should be clean without a save")
			}
			if len(folder.entries) != 1 || folder.entries[0].diagnostic.Range.Start.Line != 1 {
				t.Fatal("the reloaded buffer must show the finding on its second line")
			}
		})
	}
}
