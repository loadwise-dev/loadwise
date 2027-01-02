package changes

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestEmptyFileEnteringSourceScopeKeepsOnlyFileLevelChecks(t *testing.T) {
	root := newRepository(t)
	write(t, root, ".gitattributes", "*.ts diff\n")
	write(t, root, "stub.txt", "")
	commitAll(t, root)
	const destination = "src/a b/stub.route.ts"
	write(t, root, destination, "")
	git(t, root, "rm", "stub.txt")
	git(t, root, "add", destination)
	for _, selection := range []Selection{{Staged: true}, {Since: "HEAD"}} {
		changed, err := maintRanges(root, selection)
		if ranges, found := changed[destination]; err != nil || !found || len(ranges) != 0 {
			t.Errorf("%+v: expected a file without line ranges, got %v, %v", selection, changed, err)
		}
	}
}

func TestSourceChangesIncludeComponentScriptsButNotMarkup(t *testing.T) {
	root := newRepository(t)
	write(t, root, "base.ts", "export {};\n")
	commitAll(t, root)
	for _, file := range []string{"app.vue", "other.svelte", "plain.html"} {
		write(t, root, file, "<script>run()</script>\n")
	}
	git(t, root, "add", ".")
	for _, options := range []SourceChangeOptions{{Staged: true}, {Ref: "HEAD"}} {
		changed, err := sourceRanges(root, options)
		want := map[string][]LineRange{"app.vue": WholeFile(), "other.svelte": WholeFile()}
		if err != nil || !reflect.DeepEqual(changed, want) {
			t.Errorf("%+v: %v %v", options, changed, err)
		}
	}
}

// Git takes UTF-16 source and a file marked `-diff` for binary and prints no hunks for them.
func TestAFileGitTakesForBinaryCountsAsWhollyChanged(t *testing.T) {
	root := newRepository(t)
	write(t, root, ".gitattributes", "marked.ts -diff\n")
	write(t, root, "wide.ts", "\xff\xfee\x00x\x00p\x00o\x00r\x00t\x00\n\x00")
	write(t, root, "marked.ts", fourLines)
	write(t, root, "logo.png", "\x89P\x00\x01")
	git(t, root, "add", ".")
	changed, err := sourceRanges(root, SourceChangeOptions{Staged: true})
	assertRanges(t, "binary", changed, err, map[string][]LineRange{"marked.ts": WholeFile(), "wide.ts": WholeFile()})
}

func TestBinaryDiffKeepsTheNewSideNameOfPathsHoldingTheGitSeparator(t *testing.T) {
	diff := strings.Join([]string{
		"diff --git a/src/a and b/new.ts b/src/a and b/new.ts",
		"new file mode 100644",
		"Binary files /dev/null and b/src/a and b/new.ts differ",
		`diff --git "a/q\t and b/file.ts" "b/q\t and b/file.ts"`,
		`Binary files "a/q\t and b/file.ts" and "b/q\t and b/file.ts" differ`,
		"diff --git a/src/a and b/removed.ts b/src/a and b/removed.ts",
		"deleted file mode 100644",
		"Binary files a/src/a and b/removed.ts and /dev/null differ",
	}, "\n")
	changed := ParseChangedRanges(diff)
	if want := []string{"src/a and b/new.ts", "q\t and b/file.ts"}; !slices.Equal(changed.Files, want) {
		t.Errorf("files %q, want %q", changed.Files, want)
	}
}

func TestParseChangedRangesReadsQuotedHeaders(t *testing.T) {
	diff := strings.Join([]string{
		`diff --git "a/src/we\"ird.ts" "b/src/we\"ird.ts"`,
		`--- "a/src/we\"ird.ts"`,
		`+++ "b/src/we\"ird.ts"`,
		"@@ -1 +1,2 @@",
		`diff --git "a/caf\303\251 x.ts" "b/caf\303\251 x.ts"`,
		`--- "a/caf\303\251 x.ts"`,
		"+++ \"b/caf\\303\\251 x.ts\"\t",
		"@@ -3 +3 @@",
		`diff --git "a/tab\there.js" "b/tab\there.js"`,
		`--- "a/tab\there.js"`,
		`+++ "b/tab\there.js"`,
		"@@ -2 +2,3 @@",
		"diff --git a/plain name.js b/plain name.js",
		"--- a/plain name.js",
		"+++ b/plain name.js\t",
		"@@ -1 +1 @@",
	}, "\n")
	want := map[string][]LineRange{
		`src/we"ird.ts`: lines([2]int{1, 2}), "café x.ts": lines([2]int{3, 3}),
		"tab\there.js": lines([2]int{2, 4}), "plain name.js": lines([2]int{1, 1}),
	}
	if got := ParseChangedRanges(diff).Ranges; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

// Windows cannot create a file named with `"`, so the name is staged straight into the index.
func TestAStagedFileWhoseNameGitQuotesIsFound(t *testing.T) {
	root := newRepository(t)
	write(t, root, "plain.ts", "export const plain = 1;\n")
	commitAll(t, root)
	write(t, root, "blob.txt", "export const one = 1;\nexport const two = 2;\n")
	blob := strings.TrimSpace(git(t, root, "hash-object", "-w", "blob.txt"))
	git(t, root, "-c", "core.protectNTFS=false", "update-index", "--add", "--cacheinfo", "100644,"+blob+`,src/we"ird.ts`)
	changed, err := sourceRanges(root, SourceChangeOptions{Staged: true})
	assertRanges(t, "quoted", changed, err, map[string][]LineRange{`src/we"ird.ts`: lines([2]int{1, math.MaxInt})})
}

func TestUnquoteGitPathReadsWhatGitQuotes(t *testing.T) {
	root := newRepository(t)
	names := []string{"café.ts", "launch 🚀.ts"}
	if runtime.GOOS != "windows" {
		names = append(names, `quoted "name" 🚀.ts`)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(names)
	for _, quotePath := range []string{"true", "false"} {
		output := git(t, root, "-c", "core.quotepath="+quotePath, "ls-files", "--others")
		got := []string{}
		for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
			got = append(got, UnquoteGitPath(strings.TrimSuffix(line, "\r")))
		}
		slices.Sort(got)
		if !slices.Equal(got, names) {
			t.Errorf("quotepath=%s: %q, want %q", quotePath, got, names)
		}
	}
	if got := UnquoteGitPath(`"an escaped \"name\" and 🚀.ts"`); got != `an escaped "name" and 🚀.ts` {
		t.Errorf("escaped: %q", got)
	}
}

// A name that cannot be decoded stays as Git wrote it, so it is never mistaken for another file.
func TestUnquoteGitPathKeepsAMalformedName(t *testing.T) {
	for _, name := range []string{`"missing.ts`, `"\😃"`, `"\303.ts"`, `"\377.ts"`} {
		if got := UnquoteGitPath(name); got != name {
			t.Errorf("UnquoteGitPath(%q) = %q, want original name", name, got)
		}
	}
	if got := UnquoteGitPath(`"\357\277\275.ts"`); got != "\uFFFD.ts" {
		t.Errorf("an encoded replacement character: %q", got)
	}
}
