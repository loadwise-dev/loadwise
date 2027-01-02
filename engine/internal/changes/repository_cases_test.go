package changes

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/nativepath"
)

// Cases of the TypeScript changed-line tests (test/shared, test/maintainability/changed-diff-prefix and
// test/maintainability/cli), run against real repositories.

const fourLines = "export const one = 1;\nexport const two = 2;\nexport const three = 3;\nexport const four = 4;\n"

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
	command.Dir = root
	output, err := command.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(output)
}

func write(t *testing.T, root, file, text string) {
	t.Helper()
	target := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRepository(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	root := t.TempDir()
	git(t, root, "init", "-q")
	return root
}

func commitAll(t *testing.T, root string) {
	t.Helper()
	git(t, root, "add", ".")
	git(t, root, "commit", "-qm", "base")
}

// changedRepository holds one commit, then every kind of change the diff can report.
func changedRepository(t *testing.T) string {
	t.Helper()
	root := newRepository(t)
	replace := func(old, new string) string { return strings.Replace(fourLines, old, new, 1) }
	write(t, root, "edited.ts", fourLines)
	write(t, root, "moved-source.ts", "export const moved = true;\n")
	write(t, root, "deleted.ts", "export const deleted = true;\n")
	write(t, root, "trimmed.ts", fourLines)
	write(t, root, "Upper.TS", fourLines)
	write(t, root, "crlf.ts", strings.ReplaceAll(fourLines, "\n", "\r\n"))
	write(t, root, "space name.ts", fourLines)
	write(t, root, "image.png", "\x00\x01\x02\x03")
	commitAll(t, root)

	write(t, root, "edited.ts", replace("three = 3", "three = 30"))
	git(t, root, "mv", "moved-source.ts", "moved.ts")
	git(t, root, "rm", "-q", "deleted.ts")
	write(t, root, "trimmed.ts", replace("export const two = 2;\n", ""))
	write(t, root, "Upper.TS", replace("one = 1", "one = 10"))
	write(t, root, "crlf.ts", strings.ReplaceAll(replace("two = 2", "two = 20"), "\n", "\r\n"))
	write(t, root, "space name.ts", fourLines+"export const five = 5;\n")
	write(t, root, "added.ts", "export const added = 1;\nexport const more = 2;\n")
	write(t, root, "image.png", "\x00\x01\x02\x04")
	git(t, root, "add", ".")
	write(t, root, "untracked.ts", "export const untracked = 1;\n")
	return root
}

// sourceRanges is CollectChangedLines with its keys made relative to the root again.
func sourceRanges(root string, options SourceChangeOptions) (map[string][]LineRange, error) {
	changed, _, err := CollectChangedLines(options, root)
	ranges := map[string][]LineRange{}
	prefix := system.FileKey(root) + string(filepath.Separator)
	for key, lines := range changed {
		ranges[filepath.ToSlash(strings.TrimPrefix(key, prefix))] = lines
	}
	return ranges, err
}

func maintRanges(root string, selection Selection) (map[string][]LineRange, error) {
	changes, _, err := ReadMaintChangedRanges(root, selection, nil)
	return changes.Ranges, err
}

type rangeReader struct {
	name string
	read func(root string, selection Selection) (map[string][]LineRange, error)
	// folded: the keys match compiler paths, so their case follows the file system.
	folded bool
	// movedFile is a file moved without edits, kept by maintainability alone for file-placement.
	movedFile map[string][]LineRange
}

var rangeReaders = []rangeReader{
	{"performance", func(root string, selection Selection) (map[string][]LineRange, error) {
		return sourceRanges(root, SourceChangeOptions{Staged: selection.Staged, Ref: selection.Since})
	}, true, nil},
	{"maintainability", maintRanges, false, map[string][]LineRange{"moved.ts": {}}},
}

// expected names the ranges the way the reader keys them.
func (reader rangeReader) expected(root string, groups ...map[string][]LineRange) map[string][]LineRange {
	expected := map[string][]LineRange{}
	for _, group := range groups {
		for file, lines := range group {
			if reader.folded {
				key := system.FileKey(filepath.Join(root, file))
				file = filepath.ToSlash(strings.TrimPrefix(key, system.FileKey(root)+string(filepath.Separator)))
			}
			if len(lines) == 0 {
				lines = nil
			}
			expected[file] = lines
		}
	}
	return expected
}

func normalized(ranges map[string][]LineRange) map[string][]LineRange {
	for file, lines := range ranges {
		if len(lines) == 0 {
			ranges[file] = nil
		}
	}
	return ranges
}

func lines(pairs ...[2]int) []LineRange {
	ranges := []LineRange{}
	for _, pair := range pairs {
		ranges = append(ranges, LineRange{pair[0], pair[1]})
	}
	return ranges
}

var (
	trackedChanges = map[string][]LineRange{
		"added.ts": lines([2]int{1, math.MaxInt}), "crlf.ts": lines([2]int{2, 2}), "edited.ts": lines([2]int{3, 3}),
		"space name.ts": lines([2]int{5, 5}), "Upper.TS": lines([2]int{1, 1}),
	}
	untrackedChange = map[string][]LineRange{"untracked.ts": lines([2]int{1, math.MaxInt})}
)

func assertRanges(t *testing.T, label string, got map[string][]LineRange, err error, want map[string][]LineRange) {
	t.Helper()
	if err != nil || !reflect.DeepEqual(normalized(got), want) {
		t.Errorf("%s: %v %v, want %v", label, got, err, want)
	}
}

func TestChangedRangesOfEveryKindOfChange(t *testing.T) {
	root := changedRepository(t)
	for _, reader := range rangeReaders {
		staged, err := reader.read(root, Selection{Staged: true})
		assertRanges(t, reader.name+" staged", staged, err, reader.expected(root, trackedChanges, reader.movedFile))
		since, err := reader.read(root, Selection{Since: "HEAD"})
		assertRanges(t, reader.name+" since", since, err, reader.expected(root, trackedChanges, reader.movedFile, untrackedChange))
		for _, ref := range []string{"", "--output=x"} {
			if _, err := reader.read(root, Selection{Since: ref}); err == nil ||
				!strings.HasPrefix(err.Error(), "--changed-since needs a git ref") {
				t.Errorf("%s ref %q: %v", reader.name, ref, err)
			}
		}
	}
}

func TestEveryFileModeAddsNonSourceTextButNotBinaries(t *testing.T) {
	root := changedRepository(t)
	write(t, root, ".env", "TOKEN=1\n")
	changed, err := sourceRanges(root, SourceChangeOptions{Ref: "HEAD", AllFiles: true})
	if err != nil || !reflect.DeepEqual(changed[".env"], lines([2]int{1, math.MaxInt})) || changed["image.png"] != nil {
		t.Errorf("%v %v", changed, err)
	}
}

func TestChangedRangesReportGitFailuresWithTheirFlag(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	for _, reader := range rangeReaders {
		for flag, selection := range map[string]Selection{"--staged": {Staged: true}, "--changed-since": {Since: "HEAD"}} {
			if _, err := reader.read(root, selection); err == nil ||
				!strings.HasPrefix(err.Error(), flag+" could not read git changes: ") {
				t.Errorf("%s %s: %v", reader.name, flag, err)
			}
		}
	}
}

func TestChangedRangesKeepNearbyEditsApart(t *testing.T) {
	root := newRepository(t)
	git(t, root, "config", "diff.interHunkContext", "5")
	write(t, root, "edited.ts", fourLines)
	commitAll(t, root)
	write(t, root, "edited.ts", strings.Replace(strings.Replace(fourLines, "one = 1", "one = 10", 1), "four = 4", "four = 40", 1))
	git(t, root, "add", ".")
	t.Setenv("GIT_DIFF_OPTS", "--unified=2")
	want := map[string][]LineRange{"edited.ts": lines([2]int{1, 1}, [2]int{4, 4})}
	for _, reader := range rangeReaders {
		for _, selection := range []Selection{{Staged: true}, {Since: "HEAD"}} {
			got, err := reader.read(root, selection)
			assertRanges(t, reader.name, got, err, want)
		}
	}
}

func TestChangedRangesIgnoreRenameSettings(t *testing.T) {
	root := newRepository(t)
	write(t, root, ".gitattributes", "*.ts diff\n")
	write(t, root, "original.ts", fourLines)
	write(t, root, "before.ts", "export const moved = true;\n")
	commitAll(t, root)
	write(t, root, "original.ts", strings.Replace(fourLines, "one = 1", "one = 10", 1))
	write(t, root, "copy.ts", fourLines)
	git(t, root, "mv", "before.ts", "moved.ts")
	git(t, root, "add", ".")
	edits := map[string][]LineRange{"original.ts": lines([2]int{1, 1}), "copy.ts": WholeFile()}
	for _, setting := range []string{"false", "copies"} {
		git(t, root, "config", "diff.renames", setting)
		for _, reader := range rangeReaders {
			got, err := reader.read(root, Selection{Staged: true})
			assertRanges(t, reader.name+" diff.renames="+setting, got, err, reader.expected(root, edits, reader.movedFile))
		}
	}
}

func TestChangedRangesAcrossExtensionRenames(t *testing.T) {
	root := newRepository(t)
	git(t, root, "config", "diff.renameLimit", "100")
	write(t, root, ".gitattributes", "*.ts diff\n*.txt diff\n")
	write(t, root, "café draft.txt", "export const moved = true;\n")
	write(t, root, "draft.txt", fourLines)
	write(t, root, "original.txt", "export const copied = true;\n")
	retired := strings.ReplaceAll(fourLines, "export const", "export let")
	write(t, root, "retired.ts", retired)
	commitAll(t, root)

	git(t, root, "mv", "café draft.txt", "moved.ts")
	git(t, root, "mv", "draft.txt", "edited.ts")
	write(t, root, "edited.ts", strings.Replace(fourLines, "two = 2", "two = 20", 1))
	// The exact move to a non-source file wins over a similar source file.
	git(t, root, "mv", "retired.ts", "retired.txt")
	write(t, root, "added.ts", strings.Replace(retired, "one = 1", "one = 10", 1))
	write(t, root, "copy.ts", "export const copied = true;\n")
	write(t, root, "empty.ts", "")
	git(t, root, "add", ".")

	want := map[string][]LineRange{"edited.ts": lines([2]int{2, 2}), "copy.ts": WholeFile(), "added.ts": WholeFile()}
	maintWant := rangeReader{}.expected(root, want, map[string][]LineRange{"moved.ts": {}, "empty.ts": {}})
	for _, selection := range []Selection{{Staged: true}, {Since: "HEAD"}} {
		all, err := sourceRanges(root, SourceChangeOptions{Staged: selection.Staged, Ref: selection.Since, AllFiles: true})
		assertRanges(t, "all files", all, err, want)
		source, err := sourceRanges(root, SourceChangeOptions{Staged: selection.Staged, Ref: selection.Since})
		assertRanges(t, "source", source, err, want)
		maint, err := maintRanges(root, selection)
		assertRanges(t, "maint", maint, err, maintWant)
	}
}

func TestTrackedDestinationsMatchGitPathspecs(t *testing.T) {
	root := newRepository(t)
	for _, file := range []string{
		"app/UPPER.TS", "app/main.mtsx", "app/page.Vue", "app/main.rs", "empty.md", "main.ts/other.txt",
		"TsConfig.base.JSON", "app/JSconfig.build.json", "app/other.json", "tsconfig-files/other.json",
	} {
		write(t, root, file, "content\n")
	}
	git(t, root, "add", ".")
	for _, scope := range []struct {
		specs []string
		match func(string) bool
	}{{sourcePathspecs, sourceDestination}, {maintPathspecs, maintDestination}} {
		args := append([]string{"ls-files", "-z", "--"}, scope.specs...)
		want := git(t, root, args...)
		var got strings.Builder
		for _, file := range strings.Split(git(t, root, "ls-files", "-z"), "\x00") {
			if scope.match(file) {
				got.WriteString(file)
				got.WriteByte(0)
			}
		}
		if got.String() != want {
			t.Errorf("%v: selected %q, Git selected %q", scope.specs, got.String(), want)
		}
	}
}

func TestChangedRangesIgnoreDiffPrefixSettings(t *testing.T) {
	for _, setting := range []string{"", "diff.mnemonicPrefix", "diff.noprefix"} {
		for _, file := range []string{"b/orders.ts", "orders.ts", "tsconfig.json", "packages/app/tsconfig.build.json"} {
			root := newRepository(t)
			write(t, root, file, "export const orders = 1;\n")
			commitAll(t, root)
			if setting != "" {
				git(t, root, "config", setting, "true")
			}
			write(t, root, file, "export const orders = 2;\n")
			git(t, root, "add", "--", file)
			for _, selection := range []Selection{{Staged: true}, {Since: "HEAD"}} {
				got, err := maintRanges(root, selection)
				assertRanges(t, setting+" "+file, got, err, map[string][]LineRange{file: lines([2]int{1, 1})})
			}
		}
	}
}

func TestStagedTypeChangesReportReplacementSourceButNoSymlinkTarget(t *testing.T) {
	root := newRepository(t)
	write(t, root, "entry.ts", "target.ts")
	git(t, root, "add", "entry.ts")
	link := strings.TrimSpace(git(t, root, "rev-parse", ":entry.ts"))
	git(t, root, "update-index", "--cacheinfo", "120000", link, "entry.ts")
	git(t, root, "commit", "-qm", "link")
	write(t, root, "entry.ts", fourLines)
	source := strings.TrimSpace(git(t, root, "hash-object", "-w", "entry.ts"))
	git(t, root, "update-index", "--cacheinfo", "100644", source, "entry.ts")
	got, err := sourceRanges(root, SourceChangeOptions{Staged: true})
	assertRanges(t, "replacement", got, err, map[string][]LineRange{"entry.ts": lines([2]int{1, math.MaxInt})})
	git(t, root, "commit", "-qm", "source")
	git(t, root, "update-index", "--cacheinfo", "120000", link, "entry.ts")
	got, err = sourceRanges(root, SourceChangeOptions{Staged: true})
	assertRanges(t, "new link", got, err, map[string][]LineRange{})
}

func TestChangedLinesThroughALinkToANestedProject(t *testing.T) {
	root, err := nativepath.Realpath(newRepository(t))
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "packages/app/site.ts", fourLines)
	write(t, root, "other.ts", fourLines)
	git(t, root, "add", ".")
	project := filepath.Join(root, "packages", "app")
	link := filepath.Join(t.TempDir(), "linked")
	if runtime.GOOS == "windows" {
		if _, err := exec.LookPath("node"); err != nil {
			t.Skip("node is unavailable to create a Windows junction")
		}
		if output, err := exec.Command("node", "-e", "require('fs').symlinkSync(...process.argv.slice(1), 'junction')", project, link).CombinedOutput(); err != nil {
			t.Fatalf("create project junction: %v %s", err, output)
		}
	} else if err := os.Symlink(project, link); err != nil {
		t.Skipf("cannot create project link: %v", err)
	}
	changed, _, err := CollectProjectChangedLines(SourceChangeOptions{Staged: true}, link, root)
	assertRanges(t, "linked project", changed, err, map[string][]LineRange{
		system.FileKey(filepath.Join(project, "site.ts")): WholeFile(),
		system.FileKey(filepath.Join(link, "site.ts")):    WholeFile(),
		system.FileKey(filepath.Join(root, "other.ts")):   WholeFile(),
	})
}

func TestUnquoteGitPathRejectsOutOfRangeOctal(t *testing.T) {
	for _, name := range []string{`"a\400.ts"`, `"b\777.ts"`, `"\141\500.ts"`} {
		if got := UnquoteGitPath(name); got != name {
			t.Errorf("UnquoteGitPath(%q) = %q, want original name", name, got)
		}
	}
	if got := UnquoteGitPath(`"\303\251.ts"`); got != "é.ts" {
		t.Errorf("valid octal bytes decoded as %q", got)
	}
}

func TestParseChangedRangesHeaders(t *testing.T) {
	for _, test := range []struct {
		name  string
		diff  []string
		files []string
		lines [][]LineRange
	}{
		{"CRLF headers", []string{"diff --git a/tsconfig.json b/tsconfig.json\r", "new file mode 100644\r", "--- /dev/null\r",
			"+++ b/tsconfig.json\r", "@@ -0,0 +1,3 @@\r", "+{\r", "+  \"compilerOptions\": { \"strict\": false }\r", "+}"},
			[]string{"tsconfig.json"}, [][]LineRange{lines([2]int{1, math.MaxInt})}},
		{"final header without LF", []string{"rename to moved.ts\r"}, []string{"moved.ts"}, [][]LineRange{nil}},
		{"no diff line", []string{"+++ b/src/with space.ts\t", "@@ -1 +1 @@", "+updated"},
			[]string{"src/with space.ts"}, [][]LineRange{lines([2]int{1, 1})}},
		{"rename with edits", []string{"diff --git a/old.ts b/renamed.ts", "similarity index 90%", "rename from old.ts",
			"rename to renamed.ts", "--- a/old.ts", "+++ b/renamed.ts", "@@ -1 +1,2 @@", "+edit"},
			[]string{"renamed.ts"}, [][]LineRange{lines([2]int{1, 2})}},
		{"added, renamed and removed lines", []string{"diff --git a/new.js b/new.js", "new file mode 100644", "--- /dev/null",
			"+++ b/new.js", "@@ -0,0 +1,3 @@", "+a", "diff --git a/old.js b/renamed.js", "similarity index 90%",
			"rename from old.js", "rename to renamed.js", "--- a/old.js", "+++ b/renamed.js", "@@ -2 +2 @@",
			"--- looks like a header but is a removed line", "+x", "@@ -10,2 +10,0 @@", "-gone", "-gone", "@@ -20,0 +21,2 @@",
			"+y", "+z"},
			[]string{"new.js", "renamed.js"}, [][]LineRange{lines([2]int{1, math.MaxInt}), lines([2]int{2, 2}, [2]int{21, 22})}},
		{"pure copy and rename", []string{"diff --git a/old.ts b/copied.ts", "similarity index 100%", "copy from old.ts",
			"copy to copied.ts", "diff --git a/a.ts b/moved.ts", "similarity index 100%", "rename from a.ts", "rename to moved.ts"},
			[]string{"copied.ts", "moved.ts"}, [][]LineRange{nil, nil}},
	} {
		changes := ParseChangedRanges(strings.Join(test.diff, "\n"))
		want := map[string][]LineRange{}
		for index, file := range test.files {
			want[file] = test.lines[index]
		}
		if !reflect.DeepEqual(changes.Files, test.files) || !reflect.DeepEqual(normalized(changes.Ranges), want) {
			t.Errorf("%s: %v %v", test.name, changes.Files, changes.Ranges)
		}
	}
}

func TestFunctionFindingsFollowChangesInsideTheFunction(t *testing.T) {
	finding := func(values ...any) *jsv.Object {
		object := jsv.NewObject()
		for index := 0; index < len(values); index += 2 {
			object.Set(values[index].(string), values[index+1])
		}
		return object
	}
	function := finding("file", "a.js", "line", 9.0, "rangeStartLine", 1.0, "rangeEndLine", 15.0, "ruleId", "deep-control-flow")
	line := finding("file", "a.js", "line", 17.0, "ruleId", "query-mutates-state")
	for _, test := range []struct {
		file    string
		changed LineRange
		kept    []*jsv.Object
	}{
		{"a.js", LineRange{3, 3}, []*jsv.Object{function}},
		{"a.js", LineRange{16, 18}, []*jsv.Object{line}},
		{"a.js", LineRange{40, 41}, []*jsv.Object{}},
		{"b.js", LineRange{1, math.MaxInt}, []*jsv.Object{}},
	} {
		changes := Changes{Files: []string{test.file}, Ranges: map[string][]LineRange{test.file: {test.changed}}}
		if got := FilterMaintToChangedLines([]*jsv.Object{function, line}, changes); !reflect.DeepEqual(got, test.kept) {
			t.Errorf("%s %v: %d findings", test.file, test.changed, len(got))
		}
	}
}

func TestChangedRangesSayThatGitMustBeOnPath(t *testing.T) {
	root := changedRepository(t)
	t.Setenv("PATH", "")
	for _, reader := range rangeReaders {
		if _, err := reader.read(root, Selection{Staged: true}); err == nil || !strings.Contains(err.Error(), "git must be on PATH") {
			t.Errorf("%s: %v", reader.name, err)
		}
	}
}
