package editorserver

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestoredNestedWorkspaceRootRefreshesEvenWhenEmpty(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "node_modules", "next.js")
	folder := &folderState{root: root}
	created := fileEvent{kind: fileCreated, filename: root}
	if directoryChange(folder, created) {
		t.Fatal("a missing root is not a restored workspace")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if classifyChange(root, root, "", false) != changeIgnored || !directoryChange(folder, created) {
		t.Fatal("the restored root should trigger directory discovery, not an incremental file update")
	}
	if directoryChange(&folderState{root: parent}, created) {
		t.Fatal("the parent should ignore the nested dependency workspace")
	}
	child := filepath.Join(root, "components")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	if createdInputDirectory(root, child) {
		t.Fatal("creating an empty child should not walk the workspace")
	}
	writeFiles(t, child, map[string]string{"sample.py": "print(1)\n"})
	if !createdInputDirectory(root, child) {
		t.Fatal("a populated child needs discovery")
	}
}

func TestCreatedDirectoryRespectsWorkspaceBoundary(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "node_modules", "workspace")
	writeFiles(t, nested, map[string]string{
		"components.v2/sample.py":       "print(1)\n",
		"readme.txt":                    "notes",
		"node_modules/hidden/sample.py": "print(2)\n",
	})
	moved := filepath.Join(nested, "components.v2")
	if createdInputDirectory(root, moved) || !createdInputDirectory(nested, moved) {
		t.Fatal("only the explicit nested workspace should rediscover the moved directory")
	}
	for _, name := range []string{"readme.txt", "missing", "node_modules", "node_modules/hidden"} {
		if createdInputDirectory(nested, filepath.Join(nested, name)) {
			t.Errorf("unexpected rediscovery for %q", name)
		}
	}
}

func TestCreatedDirectoryForcesDiscoveryInMixedBatch(t *testing.T) {
	options := scheduleOptions{hasCreatedFiles: true, sourceEditsOnly: true}
	recordChange(&options, fileEvent{kind: fileCreated, filename: "first.ts"}, changeSource, nil)
	if options.restart {
		t.Fatal("ordinary source creation should keep the existing policy observer")
	}
	recordChange(&options, fileEvent{kind: fileCreated, filename: "src"}, changeDirectory, nil)
	recordChange(&options, fileEvent{kind: fileCreated, filename: "second.ts"}, changeSource, nil)
	if !options.restart {
		t.Fatal("a directory replacement should refresh configuration dependencies")
	}
	if options.hasCreatedFiles || len(options.createdFiles) != 0 || !options.filesAddedOrRemoved || options.sourceEditsOnly {
		t.Fatal("a created directory needs full input discovery even when individual files were also created")
	}
}

func TestCreatedSourceNamedDirectoryRefreshesCachedInputs(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"orders.ts": "export {}"})
	session := &scanSession{
		sessionOptions: sessionOptions{root: root},
		loop:           newLoop(), disposed: t.Context(), probeSettled: make(chan struct{}),
	}
	go session.loop.run()
	t.Cleanup(session.loop.stop)
	initial, err := session.workspaceInputs(t.Context(), false)
	if err != nil || !initial.hasScript || initial.hasPerformancePolyglot {
		t.Fatalf("expected only script inputs: %+v, %v", initial, err)
	}

	writeFiles(t, root, map[string]string{"next.js/sample.py": "print(1)\n"})
	directory := filepath.Join(root, "next.js")
	session.loop.do(func() {
		if !session.recordCreatedFiles([]string{directory}) {
			t.Error("expected a cached probe to accept the directory-only event")
		}
	})
	updated, err := session.workspaceInputs(t.Context(), false)
	if err != nil || !updated.hasPerformancePolyglot || !updated.directoryKeys[fileKey(directory)] {
		t.Fatalf("expected Python inputs and the new directory: %+v, %v", updated, err)
	}
}
