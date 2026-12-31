package files

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// Project inventory cases: what a scan lists from Git checkouts, plain folders and linked folders.

func checkListed(t *testing.T, root string, options Options, want ...string) {
	t.Helper()
	got, err := List(root, options)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("listed %q (%v), want %q", got, err, want)
	}
}

// linkOrSkip links a file or folder, skipping where this account may not. A Windows folder takes a junction, which
// needs no privilege.
func linkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if info, err := os.Stat(target); err == nil && info.IsDir() && runtime.GOOS == "windows" {
		runCommand(t, filepath.Dir(link), "cmd", "/c", "mklink", "/J", link, target)
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
}

func TestGitInventoryDropsMissingExcludedIgnoredAndGeneratedFiles(t *testing.T) {
	root := repositoryRoot(t)
	writeFiles(t, root, "src/user.ts", "src/new.go", "src/deleted.ts", "src/exclude.ts", "src/ignored.py", "dist/output.ts",
		"assets/bundle.min.js", "assets/bundle.js.map", ".yarn/releases/yarn-4.9.2.cjs", "src/deep/keep.py", "src/deeper/other.py")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored.py\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCommand(t, root, "git", "init", "-q")
	runCommand(t, root, "git", "add", "--", "src/user.ts", "src/deleted.ts")
	if err := os.Remove(filepath.Join(root, "src", "deleted.ts")); err != nil {
		t.Fatal(err)
	}
	checkListed(t, root, Options{Exclude: []string{"src/deep", "src/exclude.ts"}}, ".gitignore", "src/deeper/other.py", "src/new.go", "src/user.ts")
	checkListed(t, filepath.Join(root, "src"), Options{Exclude: []string{"deep", "exclude.ts"}}, "deeper/other.py", "new.go", "user.ts")
}

// Windows with core.symlinks=false checks a link out as a text file holding its target; Git still records mode 120000.
func TestFilesGitRecordsAsLinksAreSkipped(t *testing.T) {
	root := repositoryRoot(t)
	writeFiles(t, root, "src/a.ts")
	if err := os.MkdirAll(filepath.Join(root, "static"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "static", "mocha.js"), []byte("../node_modules/mocha/mocha.js"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCommand(t, root, "git", "init", "-q")
	runCommand(t, root, "git", "add", "--", "src/a.ts")
	blob := runCommand(t, root, "git", "hash-object", "-w", "--", "static/mocha.js")
	runCommand(t, root, "git", "update-index", "--add", "--cacheinfo", "120000,"+blob+",static/mocha.js")
	tree := NewWorkingTree()
	for _, options := range []Options{{}, {Git: WorkspaceSource(root, tree), Shared: tree}} {
		options.Coverage = &Coverage{}
		checkListed(t, root, options, "src/a.ts")
		if !options.Coverage.SkippedLink {
			t.Error("the skipped link is not recorded")
		}
	}
}

func TestLinkedEntriesAmongKnownGitFilesAreSkipped(t *testing.T) {
	for _, test := range []struct {
		name, target, link string
		entries            []string
	}{
		{"file", "app/a.ts", "app/b.ts", []string{"a.ts", "b.ts", "missing.ts", "c.ts"}},
		{"folder", "outside", "app/b", []string{"a.ts", "b", "c.ts", "b/file.ts"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			base := repositoryRoot(t)
			writeFiles(t, base, "app/a.ts", "app/c.ts", "outside/file.ts")
			linkOrSkip(t, filepath.Join(base, filepath.FromSlash(test.target)), filepath.Join(base, filepath.FromSlash(test.link)))
			source := &brokenIndexes{t: t, entries: map[string][]string{"app": test.entries}}
			options := Options{Git: source, Coverage: &Coverage{}}
			checkListed(t, filepath.Join(base, "app"), options, "a.ts", "c.ts")
			if !options.Coverage.SkippedLink {
				t.Error("the skipped link is not recorded")
			}
		})
	}
}

func TestPlainFoldersHonorEachNestedRepositorysIgnoreRules(t *testing.T) {
	root := repositoryRoot(t)
	writeFiles(t, root, "notes.md", "api/service.py", "api/secret.py", "packages/app/main.go", "packages/app/unused.go",
		"dist/output.ts", "Lib/venv/main.py", "runtime/venv/pyvenv.cfg", "runtime/venv/library.py", "local-exclude/drop.py")
	for path, text := range map[string]string{"api/.gitignore": "secret.py\n", "packages/app/.gitignore": "unused.go\n"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runCommand(t, filepath.Join(root, "api"), "git", "init", "-q")
	runCommand(t, filepath.Join(root, "packages", "app"), "git", "init", "-q")
	checkListed(t, root, Options{Exclude: []string{"local-exclude"}}, "Lib/venv/main.py", "api/.gitignore", "api/service.py", "notes.md",
		"packages/app/.gitignore", "packages/app/main.go")
}

func TestAReplacedTrackedFolderPullsNothingFromOutside(t *testing.T) {
	base := repositoryRoot(t)
	writeFiles(t, base, "app/stale/handler.ts", "outside/handler.ts")
	root := filepath.Join(base, "app")
	runCommand(t, root, "git", "init", "-q")
	runCommand(t, root, "git", "add", "--", "stale/handler.ts")
	stale := filepath.Join(root, "stale")
	for _, path := range []string{filepath.Join(stale, "handler.ts"), stale} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	linkOrSkip(t, filepath.Join(base, "outside"), stale)
	checkListed(t, root, Options{})
}

func TestBuildOutputNamesAreSkippedOnlyAtTheRootOrBesideAManifest(t *testing.T) {
	root := repositoryRoot(t)
	writeFiles(t, root, "build/out.ts", "packages/app/package.json", "packages/app/dist/out.ts", "packages/app/src/index.ts",
		"src/build/plan.ts", "src/vendor/client.ts", "src/coverage/report.ts")
	checkListed(t, root, Options{}, "packages/app/package.json", "packages/app/src/index.ts", "src/build/plan.ts",
		"src/coverage/report.ts", "src/vendor/client.ts")
}

func TestMinifiedBundlesSourceMapsAndPnPLoadersAreLeftOut(t *testing.T) {
	root := repositoryRoot(t)
	writeFiles(t, root, ".pnp.cjs", ".pnp.js", ".pnp.loader.mjs", "app.min.js", "app.js.map", "web/.pnp.cjs", "web/app.pnp.cjs", "source.ts")
	checkListed(t, root, Options{}, "source.ts", "web/app.pnp.cjs")
}

// A caller such as a Git hook points these at its own repository, so the listing of the whole repository is not used.
func TestARedirectedIndexIsNotShared(t *testing.T) {
	root := repositoryRoot(t)
	runCommand(t, root, "git", "init", "-q")
	writeFiles(t, root, "packages/app/index.ts")
	t.Setenv("GIT_INDEX_FILE", filepath.Join(root, ".git", "index"))
	if entries, ok := WorkspaceSource(root, nil).GitEntries(filepath.Join(root, "packages", "app")); ok {
		t.Errorf("answered %q", entries.Entries)
	}
}

func TestSharedListingLeavesACanonicallyEquivalentFolderNameToItsOwnListing(t *testing.T) {
	composed, decomposed := norm.NFC.String("café"), norm.NFD.String("café")
	for _, names := range [][2]string{{decomposed, composed}, {composed, decomposed}} {
		onDisk, recorded := names[0], names[1]
		root := repositoryRoot(t)
		directory, empty := filepath.Join(root, "packages", onDisk), filepath.Join(root, "packages", "empty")
		for _, folder := range []string{directory, empty} {
			if err := os.MkdirAll(folder, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		runCommand(t, root, "git", "init", "-q")
		// Keeps the recorded form as written, so every platform sees the same mismatch.
		runCommand(t, root, "git", "config", "core.precomposeunicode", "false")
		blob := runCommand(t, root, "git", "hash-object", "-w", "--stdin")
		runCommand(t, root, "git", "update-index", "--add", "--cacheinfo", "100644,"+blob+",packages/"+recorded+"/source.ts")
		source := WorkspaceSource(root, nil)
		if entries, ok := source.GitEntries(root); !ok || !slices.Equal(entries.Entries, []string{"packages/" + recorded + "/source.ts"}) {
			t.Errorf("root: %q %v", entries.Entries, ok)
		}
		if entries, ok := source.GitEntries(directory); ok {
			t.Errorf("%q: answered %q", strings.ToValidUTF8(onDisk, "?"), entries.Entries)
		}
		if entries, ok := source.GitEntries(empty); !ok || len(entries.Entries) != 0 {
			t.Errorf("empty folder: %q %v", entries.Entries, ok)
		}
	}
}

func TestAnUnexpectedListingErrorFailsTheInventory(t *testing.T) {
	visitor := newVisitor(t.TempDir(), Options{Coverage: &Coverage{}})
	// A name with a NUL byte is refused by every system, with none of the codes a listing passes over.
	if entries, err := visitor.readChildDirectory("bad\x00name"); err == nil {
		t.Errorf("listed %v", entries)
	}
}
