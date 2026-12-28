package files

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

func TestWildmatch(t *testing.T) {
	cases := []struct {
		pattern, text  string
		pathname, path bool
	}{
		{"foo", "foo", true, true},
		{"bar", "foo", false, false},
		{"", "", true, true},
		{"???", "foo", true, true},
		{"??", "foo", false, false},
		{"*", "foo", true, true},
		{"f*", "foo", true, true},
		{"*f", "foo", false, false},
		{"*foo*", "foo", true, true},
		{"*ob*a*r*", "foobar", true, true},
		{"*ab", "aaaaaaabababab", true, true},
		{`foo\*`, "foo*", true, true},
		{`foo\*bar`, "foobar", false, false},
		{`f\\oo`, `f\oo`, true, true},
		{"*[al]?", "ball", true, true},
		{"[ten]", "ten", false, false},
		{"**[!te]", "ten", true, true},
		{"**[!ten]", "ten", false, false},
		{"t[a-g]n", "ten", true, true},
		{"t[!a-g]n", "ten", false, false},
		{"t[!a-g]n", "ton", true, true},
		{"t[^a-g]n", "ton", true, true},
		{"a[]]b", "a]b", true, true},
		{"a[]-]b", "a-b", true, true},
		{"a[]a-]b", "aab", true, true},
		{"]", "]", true, true},
		{"foo*bar", "foo/baz/bar", false, true},
		{"foo**bar", "foo/baz/bar", false, true},
		{"foo/**/bar", "foo/baz/bar", true, true},
		{"foo/**/bar", "foo/b/a/z/bar", true, true},
		{"foo/**/bar", "foo/bar", true, false},
		{"foo/**/**/bar", "foo/bar", true, false},
		{"**/foo", "foo", true, false},
		{"**/foo", "XXX/foo", true, true},
		{"**/foo", "bar/baz/foo", true, true},
		{"*/foo", "bar/baz/foo", false, true},
		{"**/bar*", "foo/bar/baz", false, true},
		{"**/bar/*", "deep/foo/bar/baz", true, true},
		{"**/bar/*", "deep/foo/bar/baz/", false, true},
		{"**/bar/**", "deep/foo/bar/baz/", true, true},
		{"**/bar/*", "deep/foo/bar", false, false},
		{"**/bar/**", "deep/foo/bar/", true, true},
		{"*/*/*", "foo/bba/arr", true, true},
		{"*/*/*", "foo/bb/aa/rr", false, true},
		{"a[!c]b", "a/b", false, true},
		{"[[:alpha:]][[:digit:]][[:upper:]]", "a1B", true, true},
		{"[[:digit:][:upper:][:space:]]", "a", false, false},
		{"-*-*-*-*-*-*-12-*-*-*-m-*-*-*", "-adobe-courier-bold-o-normal--12-120-75-75-m-70-iso8859-1", true, true},
	}
	for _, test := range cases {
		if got := wildmatch(test.pattern, test.text, wildPathname); got != test.pathname {
			t.Errorf("wildmatch(%q, %q, pathname) = %v", test.pattern, test.text, got)
		}
		if got := wildmatch(test.pattern, test.text, 0); got != test.path {
			t.Errorf("wildmatch(%q, %q) = %v", test.pattern, test.text, got)
		}
	}
	if !wildmatch("[A-Z]", "a", wildPathname|wildCasefold) || !wildmatch("[a-z]", "A", wildCasefold) || wildmatch(`\A`, "A", wildCasefold) {
		t.Error("case folding differs from Git")
	}
}

func TestPosixPaths(t *testing.T) {
	joins := [][3]string{
		{".", "a/b", "a/b"}, {".", "sub/", "sub/"}, {"sub/", "x", "sub/x"}, {"a", "../b", "b"},
		{"a", "./b//c/", "a/b/c/"}, {".", "..", ".."}, {"a/b", "", "a/b"},
	}
	for _, join := range joins {
		if got := posixJoin(join[0], join[1]); got != join[2] {
			t.Errorf("posixJoin(%q, %q) = %q, want %q", join[0], join[1], got, join[2])
		}
	}
	dirnames := map[string]string{"sub/": ".", "a/b/": "a", "a": ".", "/a": "/", "a//b": "a/", "": "."}
	for path, want := range dirnames {
		if got := nodepath.Posix.Dirname(path); got != want {
			t.Errorf("nodepath.Posix.Dirname(%q) = %q, want %q", path, got, want)
		}
	}
	basenames := map[string]string{"sub/": "sub", "a/b": "b", "a": "a", "/": ""}
	for path, want := range basenames {
		if got := nodepath.Posix.Basename(path); got != want {
			t.Errorf("nodepath.Posix.Basename(%q) = %q, want %q", path, got, want)
		}
	}
	exclusions := map[string]string{"./src/": "src", `a\b\`: "a/b", "/": "", "": ".", "a/../..": ".."}
	for value, want := range exclusions {
		if got := normalizeExclusion(value); got != want {
			t.Errorf("normalizeExclusion(%q) = %q, want %q", value, got, want)
		}
	}
	for path, want := range map[string]bool{"a.min.js": true, "web/main.dart.js": true, "src/dart.js": false, "A.MIN.CJS": true, "x.map": true, "x.min.ts": false, "min.js": false, "a.min.mjs": true, "b.css.map": true,
		".pnp.cjs": true, "packages/web/.pnp.loader.mjs": true, ".pnp.js": true, "a.pnp.cjs": false, "pnp.cjs": false} {
		if generatedFile(path) != want {
			t.Errorf("generatedFile(%q) != %v", path, want)
		}
	}
}

// TestNativeListingMatchesGit checks the native untracked walk against `git ls-files` on tricky exclude rules.
func TestNativeListingMatchesGit(t *testing.T) {
	for _, ignoreCase := range []string{"true", "false"} {
		// Git turns precomposeunicode on by itself on macOS.
		precompose := ignoreCase
		t.Run("ignorecase="+ignoreCase, func(t *testing.T) {
			root := t.TempDir()
			runCommand(t, root, "git", "init", "-q")
			runCommand(t, root, "git", "config", "core.ignorecase", ignoreCase)
			runCommand(t, root, "git", "config", "core.precomposeunicode", precompose)
			write := func(path, text string) {
				target := filepath.Join(root, filepath.FromSlash(path))
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write(".gitignore", "\xef\xbb\xbf*.o\n/root-only.txt\ndir-only/\na/**/z.txt\n**/deep\nx?y.txt\n[abc]-file.txt\n"+
				"[!d]-neg.txt\n\\!bang.txt\nfoo/*/bar.txt\n**/*.gen.ts\nbuild/**\n!build/keep.txt\nMixed.CASE\n*.[ch]\n"+
				"logs/\n!logs/important.log\nsub/**/inner\n  \n#comment\n\\#lit\ntrail.txt  \nesc\\ \nwild[\nclass[[:digit:]].txt\n")
			write(".git/info/exclude", "excluded-by-info.txt\n")
			for _, path := range []string{
				"keep.c", "x.o", "src/y.o", "root-only.txt", "src/root-only.txt", "dir-only/f.txt", "src/dir-only",
				"a/z.txt", "a/b/c/z.txt", "b/a/z.txt", "deep/x.txt", "src/deep", "x1y.txt", "x/y.txt", "a-file.txt",
				"d-file.txt", "c-neg.txt", "d-neg.txt", "!bang.txt", "foo/q/bar.txt", "foo/q/r/bar.txt", "lib/x.gen.ts",
				"build/out.js", "build/keep.txt", "mixed.case", "Mixed.CASE.txt", "logs/important.log",
				"sub/inner", "sub/x/inner/f.txt", "#lit", "trail.txt", "wild[", "class1.txt", "classx.txt",
				"excluded-by-info.txt", "plain.txt", "nested/.gitignore", "nested/a.txt", "nested/b.skip", "nested/c/.gitignore",
				"nested/c/d.skip", "nested/c/e.txt", "Tracked.txt", "tracked-dir/a.txt", "tracked-dir/untracked.txt",
			} {
				write(path, "")
			}
			write("nested/.gitignore", "*.skip\r\n!c/\r\n")
			write("nested/c/.gitignore", "!d.skip\ne.txt\n")
			runCommand(t, root, "git", "add", "-f", "Tracked.txt", "tracked-dir/a.txt", "x.o")
			write("tracked-dir/.gitignore", "*\n")
			for _, directory := range []string{root, filepath.Join(root, "nested"), filepath.Join(root, "sub"), filepath.Join(root, "build")} {
				native, ok := nativeListing(directory, NewWorkingTree())
				if !ok {
					t.Fatalf("%s: native listing deferred to Git", directory)
				}
				git := runGit(directory, listingArguments, listingBuffer)
				nativeEntries, _, _ := workingTreeEntries(native.stdout)
				gitEntries, _, _ := workingTreeEntries(git.stdout)
				slices.Sort(nativeEntries)
				slices.Sort(gitEntries)
				if !slices.Equal(nativeEntries, gitEntries) {
					t.Errorf("%s:\nnative %v\n   git %v", directory, nativeEntries, gitEntries)
				}
			}
		})
	}
}

// TestIndexMatchesGit checks the index reader against `git ls-files -s -v --cached` byte for byte.
func TestIndexMatchesGit(t *testing.T) {
	root := t.TempDir()
	runCommand(t, root, "git", "init", "-q", "-b", "main")
	runCommand(t, root, "git", "config", "user.email", "test@example.com")
	runCommand(t, root, "git", "config", "user.name", "Test")
	for path, text := range map[string]string{"a.txt": "a", "dir/b.txt": "b", "dir/sub/c.txt": "c", "dir/sub/d.txt": "d", "zz.sh": "z", "conflict.txt": "base\n"} {
		target := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runCommand(t, root, "git", "add", ".")
	runCommand(t, root, "git", "update-index", "--chmod=+x", "zz.sh")
	runCommand(t, root, "git", "commit", "-q", "-m", "base")
	runCommand(t, root, "git", "checkout", "-q", "-b", "other")
	if err := os.WriteFile(filepath.Join(root, "conflict.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCommand(t, root, "git", "commit", "-q", "-am", "other")
	runCommand(t, root, "git", "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(root, "conflict.txt"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCommand(t, root, "git", "commit", "-q", "-am", "main")
	exec.Command("git", "-C", root, "merge", "-q", "other").Run()
	runCommand(t, root, "git", "update-index", "--assume-unchanged", "a.txt")
	for _, version := range []string{"2", "3", "4"} {
		runCommand(t, root, "git", "update-index", "--index-version", version)
		for _, directory := range []string{root, filepath.Join(root, "dir")} {
			prefix := strings.TrimSuffix(runGit(directory, []string{"rev-parse", "--show-prefix"}, defaultGitBuffer).stdout, "\n")
			entries, ok := readIndex(filepath.Join(root, ".git", "index"), 20)
			if !ok {
				t.Fatalf("version %s: index not read", version)
			}
			want := runGit(directory, []string{"ls-files", "-s", "-v", "--cached", "-z", "--", "."}, listingBuffer).stdout
			if got := cachedListing(entries, prefix); got != want {
				t.Errorf("version %s, %s:\n got %q\nwant %q", version, directory, got, want)
			}
		}
	}
}

// TestNativeListingDefers checks that links and nested repositories leave the untracked listing to Git.
func TestNativeListingDefers(t *testing.T) {
	root := t.TempDir()
	runCommand(t, root, "git", "init", "-q")
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	runCommand(t, filepath.Join(root, "nested"), "git", "init", "-q")
	if _, ok := nativeListing(root, NewWorkingTree()); ok {
		t.Error("an untracked nested repository was listed natively")
	}
	if result, ok := nativeListing(t.TempDir(), NewWorkingTree()); !ok || result.status == 0 {
		t.Errorf("a folder outside Git: ok %v, status %d", ok, result.status)
	}
}

// TestNativeListingLeavesComposedNamesToGit checks that a name core.precomposeunicode may respell is listed by Git, and
// by the engine where Git keeps the spelling of the disk.
func TestNativeListingLeavesComposedNamesToGit(t *testing.T) {
	for _, precompose := range []bool{true, false} {
		root := t.TempDir()
		runCommand(t, root, "git", "init", "-q")
		runCommand(t, root, "git", "config", "core.precomposeunicode", strconv.FormatBool(precompose))
		if _, ok := nativeListing(root, NewWorkingTree()); !ok {
			t.Errorf("precomposeunicode %v: a folder without such a name was left to Git", precompose)
		}
		if err := os.WriteFile(filepath.Join(root, "cafe\u0301.ts"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, ok := nativeListing(root, NewWorkingTree()); ok == precompose {
			t.Errorf("precomposeunicode %v: listed natively %v", precompose, ok)
		}
	}
}

func TestWorkspaceSource(t *testing.T) {
	// The shared listing answers only for the on-disk spelling, not a short 8.3 temporary path.
	root, err := realpathNative(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runCommand(t, root, "git", "init", "-q")
	for _, path := range []string{"packages/a/index.ts", "packages/a/lib/x.ts", "packages/b/index.ts", "root.ts"} {
		target := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runCommand(t, root, "git", "add", "packages/a/index.ts")
	tree := NewWorkingTree()
	source := WorkspaceSource(root, tree)
	for _, directory := range []string{root, filepath.Join(root, "packages", "a"), filepath.Join(root, "packages", "b")} {
		shared, err := List(directory, Options{Git: source, Shared: tree})
		if err != nil {
			t.Fatal(err)
		}
		alone, err := List(directory, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(shared, alone) {
			t.Errorf("%s: shared %v, alone %v", directory, shared, alone)
		}
	}
	entries, ok := source.GitEntries(filepath.Join(root, "packages", "a"))
	if !ok || !slices.Equal(entries.Entries, []string{"index.ts", "lib/x.ts"}) {
		t.Errorf("packages/a entries %v, %v", entries.Entries, ok)
	}
	if _, ok := source.GitEntries(filepath.Join(root, "missing")); ok {
		t.Error("a missing directory was answered from the shared listing")
	}
}
