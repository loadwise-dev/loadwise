package files

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The shared repository listing cases of test/shared/workspaces.test.ts, with its expected values.

func writeFiles(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		target := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// checkShared lists the folder with the listing of the whole repository and on its own; both must be the wanted files.
func checkShared(t *testing.T, root string, folder string, want ...string) {
	t.Helper()
	tree := NewWorkingTree()
	directory := filepath.Join(root, filepath.FromSlash(folder))
	for label, options := range map[string]Options{"shared": {Git: WorkspaceSource(root, tree), Shared: tree}, "alone": {}} {
		got, err := List(directory, options)
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s %s: %q (%v), want %q", label, folder, got, err, want)
		}
	}
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := realpathNative(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWorkspaceExclusionsBeforeNestedGit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	writeFiles(t, root, "nested/.git", "nested/inside.ts", "packages/Web/app.ts", "packages/WebKit/keep.ts", "Api.ts")
	source := &brokenIndexes{t: t, entries: map[string][]string{
		"root":   {"nested/", "packages/Web/app.ts", "packages/WebKit/keep.ts", "Api.ts"},
		"nested": {"inside.ts"},
	}}
	got, err := List(root, Options{Git: source, Exclude: []string{"nested", "./packages/web/", "api.ts"}})
	want := []string{"Api.ts", "packages/Web/app.ts", "packages/WebKit/keep.ts"}
	if runtime.GOOS == "windows" {
		want = []string{"packages/WebKit/keep.ts"}
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("listed %q (%v), want %q", got, err, want)
	}
	if source.listed != 1 {
		t.Errorf("listed %d repositories, want only the root", source.listed)
	}
}

func TestSharedListingStopsAtIgnoreRulesAndNestedRepositories(t *testing.T) {
	root := repositoryRoot(t)
	runCommand(t, root, "git", "init", "-q")
	writeFiles(t, root, "packages/app/start here.ts", "packages/app/tracked.ts", "packages/app/deleted.ts",
		"packages/app/private.ts", "packages/app/nested/quiet.ts", "packages/app/nested/visible.ts",
		"packages/application/index.ts", "packages/ignored/index.ts")
	for path, text := range map[string]string{".gitignore": "packages/ignored/\n", "packages/app/.gitignore": "private.ts\n",
		"packages/app/nested/.gitignore": "quiet.ts\n"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runCommand(t, root, "git", "add", "packages/app/tracked.ts", "packages/app/deleted.ts")
	runCommand(t, filepath.Join(root, "packages", "app", "nested"), "git", "init", "-q")
	if err := os.Remove(filepath.Join(root, "packages", "app", "deleted.ts")); err != nil {
		t.Fatal(err)
	}
	checkShared(t, root, "packages/app", ".gitignore", "nested/.gitignore", "nested/visible.ts", "start here.ts", "tracked.ts")
	checkShared(t, root, "packages/application", "index.ts")
	checkShared(t, root, "packages/ignored")
}

func TestSharedListingKeepsTrackedFilesAfterACaseOnlyRename(t *testing.T) {
	root := repositoryRoot(t)
	writeFiles(t, root, "packages/App/source.ts")
	original, renamed := filepath.Join(root, "packages", "App"), filepath.Join(root, "packages", "app")
	if _, err := os.Stat(renamed); err != nil {
		t.Skip("requires a case-insensitive filesystem")
	}
	runCommand(t, root, "git", "init", "-q")
	runCommand(t, root, "git", "config", "core.ignorecase", "true")
	runCommand(t, root, "git", "add", "packages/App")
	temporary := filepath.Join(root, "packages", "renaming-app")
	for _, step := range [][2]string{{original, temporary}, {temporary, renamed}} {
		if err := os.Rename(step[0], step[1]); err != nil {
			t.Fatal(err)
		}
	}
	checkShared(t, root, "packages/app", "source.ts")
	writeFiles(t, root, "packages/app/new.ts")
	checkShared(t, root, "packages/app", "new.ts", "source.ts")
}

func TestSharedListingAcceptsAWindowsPathInAnotherCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows paths compare case-insensitively")
	}
	root := repositoryRoot(t)
	runCommand(t, root, "git", "init", "-q")
	writeFiles(t, root, "packages/app/index.ts")
	retyped := strings.ToLower(root[:1]) + root[1:]
	tree := NewWorkingTree()
	got, err := List(filepath.Join(retyped, "PACKAGES", "App"), Options{Git: WorkspaceSource(retyped, tree), Shared: tree})
	if err != nil || !slices.Equal(got, []string{"index.ts"}) {
		t.Errorf("%q (%v)", got, err)
	}
}

func TestSharedListingUsesTheLinkedWorktreeIndex(t *testing.T) {
	fixture := repositoryRoot(t)
	root, linked := filepath.Join(fixture, "base"), filepath.Join(fixture, "linked")
	writeFiles(t, fixture, "base/packages/app/index.ts")
	runCommand(t, root, "git", "init", "-q")
	runCommand(t, root, "git", "add", ".")
	runCommand(t, root, "git", "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "Fixture")
	runCommand(t, root, "git", "worktree", "add", "--detach", "-q", linked, "HEAD")
	writeFiles(t, linked, "packages/app/linked.ts")
	runCommand(t, filepath.Join(linked, "packages", "app"), "git", "add", "linked.ts")
	checkShared(t, linked, "packages/app", "index.ts", "linked.ts")
	checkShared(t, root, "packages/app", "index.ts")
}
