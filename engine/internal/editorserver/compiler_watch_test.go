package editorserver

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/watch"
)

func TestEditorCompilerDependenciesForSourceFolder(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"tsconfig.json":     `{"files":["pkg/src/app.tsx"]}`,
		"pkg/package.json":  "{}",
		"pkg/tsconfig.json": `{"extends":"./jsx","include":["src"]}`,
		"pkg/jsx.json":      `{"compilerOptions":{"jsxImportSource":"solid-js"}}`,
		"pkg/src/app.tsx":   "export {}",
	})
	files := watch.EditorCompilerDependencies(filepath.Join(root, "pkg", "src"), "", nil)
	for _, name := range []string{"pkg/tsconfig.json", "pkg/jsx.json", "tsconfig.json"} {
		want := name != "tsconfig.json"
		match := func(file string) bool { return fileKey(file) == fileKey(filepath.Join(root, name)) }
		if slices.ContainsFunc(files, match) != want {
			t.Errorf("watch %s = %v, want %v in %v", name, !want, want, files)
		}
	}
}

func TestEditorSkipsMissingAncestorsWithoutCompilerProject(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"package.json": "{}", "views/Card.vue": "<template/>"})
	if files := watch.EditorCompilerDependencies(filepath.Join(root, "views"), "", nil); len(files) != 0 {
		t.Fatalf("unexpected ancestor watches for standalone views: %v", files)
	}
}

func TestKnownAncestorWatchSurvivesRemovalAndRestoration(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"package.json":  "{}",
		"tsconfig.json": `{"files":["src/app.ts"]}`,
		"src/app.ts":    "export {}",
	})
	config := filepath.Join(root, "tsconfig.json")
	folder := &folderState{root: filepath.Join(root, "src")}
	recorded := newRecordedConnection()
	editor := &server{
		folders:      []*folderState{folder},
		inherited:    map[*folderState]map[string]*struct{ _ byte }{},
		capabilities: clientCapabilities{watchRegistration: true},
		watches:      projectWatches{connection: recorded.connection},
	}
	session := &scanSession{loop: newLoop(), disposed: t.Context(), sessionOptions: sessionOptions{
		root:          folder.root,
		settings:      func() settings { return mergedSettings() },
		onPolicyFiles: func(files []string) { editor.updateInheritedPolicyWatches(folder, files) },
	}}
	folder.session = session
	go session.loop.run()
	t.Cleanup(session.loop.stop)
	refresh := func() {
		t.Helper()
		if _, err := session.projectCheckers(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	requests := recorded.sent(t)
	if len(requests) != 1 || requests[0]["method"] != "client/registerCapability" {
		t.Fatalf("expected one ancestor watch, got %v", requests)
	}
	session.loop.do(func() {
		recorded.answerTo(requests[0], "null", "")
		session.stopTimer()
	})
	refresh()
	if messages := recorded.sent(t); len(messages) != 0 {
		t.Fatalf("acknowledgement toggled the subscription: %v", messages)
	}
	for _, kind := range []int{fileDeleted, fileCreated} {
		from, to := config, config+".saved"
		if kind == fileCreated {
			from, to = to, from
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
		session.loop.do(func() {
			session.restartRequested = false
			editor.filesChanged([]fileEvent{{filename: config, kind: kind}}, nil)
			session.stopTimer()
			if !session.restartRequested {
				t.Errorf("ancestor event %d did not request a restart", kind)
			}
		})
		refresh()
		if messages := recorded.sent(t); len(messages) != 0 {
			t.Fatalf("unchanged subscription was replaced: %v", messages)
		}
	}
}

func TestInheritedCompilerInputRestartsEditor(t *testing.T) {
	session := newTestSession(t, map[string]string{
		"tsconfig.json":        `{"extends":"./base","files":["app.tsx"]}`,
		"base.json":            `{"extends":"./jsx.json"}`,
		"jsx.json":             `{"compilerOptions":{"jsxImportSource":"solid-js"}}`,
		"app.tsx":              "export {}",
		"loadwise.config.json": `{"extends":"./policy.json"}`,
		"policy.json":          "{}",
		"other.json":           "{}",
	})
	folder := &folderState{root: session.root, session: session.session}
	editor := &server{
		folders:   []*folderState{folder},
		inherited: map[*folderState]map[string]*struct{ _ byte }{},
	}
	session.loop.do(func() {
		session.session.onPolicyFiles = func(files []string) {
			editor.updateInheritedPolicyWatches(folder, files)
		}
	})
	refresh := func() {
		t.Helper()
		if _, err := session.session.projectCheckers(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	change := func(name string, wantRestart bool) {
		t.Helper()
		session.loop.do(func() {
			session.session.restartRequested = false
			editor.filesChanged([]fileEvent{{filename: filepath.Join(session.root, name), kind: fileChanged}}, nil)
			session.session.stopTimer()
			if session.session.restartRequested != wantRestart {
				t.Errorf("restart after editing %s = %v, want %v", name, session.session.restartRequested, wantRestart)
			}
		})
	}
	refresh()
	change("other.json", false)
	change("jsx.json", true)
	writeFiles(t, session.root, map[string]string{"base.json": `{"extends":"./other.json"}`})
	change("base.json", true)
	refresh()
	change("jsx.json", false)
	change("other.json", true)
	change("policy.json", true)
}

func TestExplicitEditorProjectTracksMissingCompilerBase(t *testing.T) {
	session := newTestSession(t, map[string]string{
		"tsconfig.json":   `{"extends":"./unused.json"}`,
		"unused.json":     "{}",
		"config/app.json": `{"extends":"../base","files":["../app.ts"]}`,
		"app.ts":          "export {}",
	})
	var files []string
	session.loop.do(func() {
		session.session.settings = func() settings { return settings{enabled: true, project: "config/app.json"} }
		session.session.onPolicyFiles = func(paths []string) { files = paths }
	})
	if _, err := session.session.projectCheckers(t.Context()); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, filename := range files {
		switch fileKey(filename) {
		case fileKey(filepath.Join(session.root, "base.json")):
			found = true
		case fileKey(filepath.Join(session.root, "unused.json")):
			t.Error("tracked the default project despite an explicit project")
		}
	}
	if !found {
		t.Fatalf("missing base.json restoration watch in %v", files)
	}
}
