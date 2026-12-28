package files

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// lockedCheckout is a Git checkout whose folders packages/a/locked, ignored and node_modules cannot be listed.
// packages/a/locked holds one tracked and one untracked file.
func lockedCheckout(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	steps := []fixtureStep{
		{Op: "git", Args: []string{"init", "-q"}},
		{Op: "write", Path: ".gitignore", Text: "ignored/\n"},
		{Op: "write", Path: "packages/a/index.ts"},
		{Op: "write", Path: "packages/a/locked/tracked.ts"},
		{Op: "git", Args: []string{"add", "."}},
		{Op: "write", Path: "packages/a/locked/untracked.ts"},
		{Op: "write", Path: "packages/b/index.ts"},
		{Op: "write", Path: "ignored/x.ts"},
		{Op: "write", Path: "node_modules/x.ts"},
		{Op: "deny", Path: "packages/a/locked"},
		{Op: "deny", Path: "ignored"},
		{Op: "deny", Path: "node_modules"},
	}
	if !build(t, root, steps) {
		t.Skip("this platform cannot create the fixture")
	}
	return root
}

func skippedBelow(root string, coverage *Coverage) []string {
	names := []string{}
	for _, skipped := range coverage.SkippedFiles {
		relative, _ := filepath.Rel(root, skipped.File)
		names = append(names, filepath.ToSlash(relative))
	}
	return names
}

// Git lists a folder it cannot open as if it were empty, with a warning.
func TestAFolderGitCouldNotOpenIsRecorded(t *testing.T) {
	t.Setenv("LANGUAGE", "de")
	root := lockedCheckout(t)
	for _, testCase := range []struct {
		folder  string
		options Options
		want    []string
	}{
		{folder: ".", want: []string{"packages/a/locked"}},
		{folder: "packages/a", want: []string{"packages/a/locked"}},
		{folder: "packages/b", want: []string{}},
		{folder: ".", options: Options{Exclude: []string{"packages/a"}}, want: []string{}},
		{folder: ".", options: Options{IsIgnored: func(file string, subtree bool) bool {
			return subtree && file == "packages/a/locked"
		}}, want: []string{}},
	} {
		for _, shared := range []bool{false, true} {
			coverage := &Coverage{}
			options := testCase.options
			options.Coverage, options.Shared = coverage, NewWorkingTree()
			if shared {
				options.Git = WorkspaceSource(root, options.Shared)
			}
			listed, err := List(filepath.Join(root, testCase.folder), options)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(listed, "index.ts") && !slices.Contains(listed, "packages/b/index.ts") {
				t.Errorf("%s: the readable files are missing from %v", testCase.folder, listed)
			}
			if got := skippedBelow(root, coverage); !reflect.DeepEqual(got, testCase.want) {
				t.Errorf("%s (shared %v): skipped %v, want %v", testCase.folder, shared, got, testCase.want)
			}
			for _, note := range coverage.Notes(root) {
				if !strings.HasPrefix(note, "Note: packages/a/locked: Could not list directory (E") || !IsSkippedNote(note) {
					t.Errorf("%s (shared %v): note %q", testCase.folder, shared, note)
				}
			}
		}
	}
}

// Outside Git a root that cannot be listed fails the listing.
func TestARootGitCouldNotOpenFailsTheListing(t *testing.T) {
	root := lockedCheckout(t)
	if listed, err := List(filepath.Join(root, "packages", "a", "locked"), Options{}); err == nil {
		t.Errorf("listed a root that cannot be opened: %v", listed)
	}
}

// Git's warning may name a folder that Loadwise can read, one its text garbles, or none that can be told.
func TestEveryFolderGitWarnsAboutIsRecorded(t *testing.T) {
	root := t.TempDir()
	for _, folder := range []string{"src", "out/node_modules/a", "left/deep"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	coverage := &Coverage{}
	listing := newVisitor(root, Options{Coverage: coverage, Exclude: []string{"left"}})
	if err := listing.recordUnopened(".", []string{"src", "line?break", "out/node_modules/a", "left/deep", "."}); err != nil {
		t.Fatal(err)
	}
	want := []SkippedFile{
		{File: filepath.Join(root, "src"), Reason: "Could not list directory (not opened by Git)"},
		{File: filepath.Join(root, "line?break"), Reason: "Could not list directory (ENOENT)"},
		{File: root, Reason: "Could not list directory (not opened by Git)"},
	}
	if !reflect.DeepEqual(coverage.SkippedFiles, want) {
		t.Errorf("recorded %+v, want %+v", coverage.SkippedFiles, want)
	}
}
