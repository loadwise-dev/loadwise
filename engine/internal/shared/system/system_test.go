package system

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/internal/vfs/vfstest"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// testRoot is the drive the virtual paths live on, so they resolve to themselves on Windows and POSIX alike.
var testRoot = strings.TrimSuffix(virtualPath(nativeResolve("/")), "/")

func TestGlobExpression(t *testing.T) {
	classes := GlobOptions{CharacterClasses: true}
	cases := []struct {
		pattern string
		options GlobOptions
		text    string
		want    bool
	}{
		{"*.ts", GlobOptions{}, "a.ts", true},
		{"*.ts", GlobOptions{}, "a/b.ts", false},
		{"**/*.ts", GlobOptions{}, "a/b/c.ts", true},
		{"**/*.ts", GlobOptions{}, "c.ts", true},
		{"src/**", GlobOptions{}, "src/a/b", true},
		{"src/{a,b}/*.js", GlobOptions{}, "src/a/x.js", true},
		{"src/{a,b}/*.js", GlobOptions{}, "src/c/x.js", false},
		{"a?c", GlobOptions{}, "abc", true},
		{"a?c", GlobOptions{}, "a/c", false},
		{"app/[id]/page.tsx", GlobOptions{}, "app/[id]/page.tsx", true},
		{"app/[id]/page.tsx", GlobOptions{}, "app/i/page.tsx", false},
		{"file[0-9].txt", classes, "file3.txt", true},
		{"file[0-9].txt", classes, "filex.txt", false},
		{"file[!0-9].txt", classes, "filex.txt", true},
		{"file[!0-9].txt", classes, "file3.txt", false},
		{"[!].txt", classes, "[!].txt", true},
		{"a{b,c", GlobOptions{}, "a{b,c", true},
		{"a***b", GlobOptions{}, "a/x/b", true},
		{"{a,{b,c}}x", GlobOptions{}, "cx", true},
		{"?", GlobOptions{}, "é", true},
		{"?", GlobOptions{}, "😀", false},
		{"??", GlobOptions{}, "😀", true},
	}
	for _, testCase := range cases {
		got := GlobExpression(testCase.pattern, testCase.options).Test(testCase.text)
		if got != testCase.want {
			t.Errorf("GlobExpression(%q, %v).Test(%q) = %v, want %v", testCase.pattern, testCase.options, testCase.text, got, testCase.want)
		}
	}
}

func TestGlobMatchers(t *testing.T) {
	matches := CreateGlobMatcher([]string{"./generated/", "*.log"})
	for text, want := range map[string]bool{"generated": true, "generated/a/b": true, "generatedx": false, "x.log": true, "a/x.log": false} {
		if matches(text) != want {
			t.Errorf("matcher(%q) = %v, want %v", text, !want, want)
		}
	}
	if CreateGlobMatcher(nil)("anything") {
		t.Error("an empty matcher matched")
	}

	ignore := CreateIgnoreMatcher([]IgnorePattern{{Pattern: "dist"}, {Include: "dist/keep.js", IsInclude: true}})
	for _, testCase := range []struct {
		file    string
		subtree bool
		want    bool
	}{
		{"dist/keep.js", false, false},
		{"dist/other.js", false, true},
		{"dist", true, false},
		{"dist", false, true},
		{"src", true, false},
	} {
		if got := ignore(testCase.file, testCase.subtree); got != testCase.want {
			t.Errorf("ignore(%q, %v) = %v, want %v", testCase.file, testCase.subtree, got, testCase.want)
		}
	}
}

func TestDidYouMean(t *testing.T) {
	candidates := []string{"check", "fix", "chuck"}
	for input, want := range map[string]string{"chekc": ` Did you mean "check"?`, "zzzzzz": "", "FIX": ` Did you mean "fix"?`, "a": ""} {
		if got := DidYouMean(input, candidates); got != want {
			t.Errorf("DidYouMean(%q) = %q, want %q", input, got, want)
		}
	}
	if got := DidYouMean("sc", []string{"sec"}); got != ` Did you mean "sec"?` {
		t.Errorf("one missing letter of a two-letter name: %q", got)
	}
	if got := DidYouMean("a", []string{"sec"}); got != "" {
		t.Errorf("a never suggests sec: %q", got)
	}
}

func TestTerminalSafe(t *testing.T) {
	cases := map[string]string{
		"a\x1b[31mb":      "a\uFFFD[31mb",
		"line\r\nnext":    "line\r\nnext",
		"over\rwrite":     "over\uFFFDwrite",
		"end\r":           "end\r",
		"tab\there":       "tab\there",
		"bidi\u202ex":     "bidi\uFFFDx",
		"c1\u0085x":       "c1\uFFFDx",
		"\r\r\n":          "\uFFFD\r\n",
		"plain é 😀":       "plain é 😀",
		"del\x7fchar\x00": "del\uFFFDchar\uFFFD",
	}
	for input, want := range cases {
		if got := TerminalSafe(input); got != want {
			t.Errorf("TerminalSafe(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestTerminalStyle(t *testing.T) {
	if got := StyleSectionHeader("Performance", false); got != "== Performance ==" {
		t.Errorf("plain header: %q", got)
	}
	if got := StyleTerminalLine("  + added", false); got != "  + added" {
		t.Errorf("disabled style changed the line: %q", got)
	}
	if got := StyleTerminalLine("  + added", true); got != "\x1b[32m  + added\x1b[0m" {
		t.Errorf("added diff line: %q", got)
	}
	single := StyleTerminalLine("src/a.ts:3:4 [rule #ab12] high: Something wrong", true)
	want := "\x1b[36msrc/a.ts:3:4\x1b[0m \x1b[1;37m[rule #ab12]\x1b[0m \x1b[31m\x1b[1mhigh\x1b[0m\x1b[2m:\x1b[0m Something wrong"
	if single != want {
		t.Errorf("single header: %q, want %q", single, want)
	}
	if got := StyleTerminalLine("5 files, 0 findings", true); got != "\x1b[1;32m✓ 5 files, 0 findings\x1b[0m" {
		t.Errorf("clean summary: %q", got)
	}
	if got := StyleTerminalText("  - gone\nplain\n", true); got != "\x1b[31m  - gone\x1b[0m\nplain\n" {
		t.Errorf("text block: %q", got)
	}
	if got := StylePatchLine("@@ -1 +1 @@", true); got != "\x1b[36m@@ -1 +1 @@\x1b[0m" {
		t.Errorf("hunk header: %q", got)
	}
}

func TestTextHelpers(t *testing.T) {
	if got := PackageNameOf("@scope/name/sub"); got != "@scope/name" {
		t.Errorf("scoped: %q", got)
	}
	if got := PackageNameOf("lodash/fp"); got != "lodash" {
		t.Errorf("plain: %q", got)
	}
	if got := PackageNameOf("@scope"); got != "@scope/undefined" {
		t.Errorf("scope alone keeps the TypeScript's template result: %q", got)
	}
	if got := EscapeRegExp("a.b*c(d)[e]\\f$"); got != `a\.b\*c\(d\)\[e\]\\f\$` {
		t.Errorf("EscapeRegExp: %q", got)
	}
	if got := SnakeCase("fooBarBaz2Qux"); got != "foo_bar_baz2_qux" {
		t.Errorf("SnakeCase: %q", got)
	}
	if got := SnakeCase("HTTPServer"); got != "http_server" && got != "httpserver" {
		t.Errorf("SnakeCase of an acronym: %q", got)
	}
	if got := QuoteTable("public.users", `"`); got != `"public"."users"` {
		t.Errorf("QuoteTable: %q", got)
	}
	if got := QuoteIdentifier(`a"b`, `"`); got != `"a""b"` {
		t.Errorf("QuoteIdentifier: %q", got)
	}
	if SkipLineComment("ab\ncd", 0) != 2 || SkipLineComment("abc", 0) != 3 || SkipLineComment("abc", 9) != 3 {
		t.Error("SkipLineComment")
	}
	if CompareText("a", "b") != -1 || CompareText("b", "a") != 1 || CompareText("a", "a") != 0 || CompareText("😀", "\uFFFF") != -1 {
		t.Error("CompareText follows UTF-16 code unit order")
	}
}

func TestPaths(t *testing.T) {
	base := t.TempDir()
	if got := RelativePosix(base, filepath.Join(base, "a", "b")); got != "a/b" {
		t.Errorf("RelativePosix: %q", got)
	}
	if got := RelativePosix(base, base); got != "" {
		t.Errorf("RelativePosix of the same path: %q", got)
	}
	if IsPathInside(base, base) || !IsPathInsideOrEqual(base, base) {
		t.Error("a path is not inside itself but is inside-or-equal")
	}
	if !IsPathInside(base, filepath.Join(base, "x", "..", "y")) {
		t.Error("child with dot segments")
	}
	if IsPathInsideOrEqual(filepath.Join(base, "b"), filepath.Join(base, "bc")) {
		t.Error("sibling sharing a prefix is not inside")
	}
	if NormalizeSlashes(`a\b/c`) != "a/b/c" {
		t.Error("NormalizeSlashes")
	}
	flavor := PathFlavor{Sep: `\`}
	if ToPosixPath(`a\b\c`, flavor) != "a/b/c" || ToPosixPath("a/b", PathFlavor{Sep: "/"}) != "a/b" {
		t.Error("ToPosixPath")
	}
	if FileKey(filepath.Join(base, "A")) == "" {
		t.Error("FileKey")
	}
}

func TestErrorCode(t *testing.T) {
	_, err := os.ReadFile(filepath.Join(t.TempDir(), "missing"))
	if ErrorCode(err) != "ENOENT" {
		t.Errorf("missing file: %q", ErrorCode(err))
	}
	if ErrorCode(nil) != "" || ErrorMessage(os.ErrExist) != os.ErrExist.Error() {
		t.Error("nil and message")
	}
}

func TestWorkingTreeListing(t *testing.T) {
	stdout := "H 100644 abc 0\tsrc/a.ts\x00H 120000 def 0\tlink\x00? new.ts\x00\x00bad record\x00"
	parsed := ParsedWorkingTree(stdout)
	if !reflect.DeepEqual(parsed.Entries, []string{"src/a.ts", "link", "new.ts"}) || !parsed.Links.Has("link") || parsed.Links.Len() != 1 {
		t.Errorf("ParsedWorkingTree: %v %v", parsed.Entries, parsed.Links.Values())
	}
	cases := directoryCases([]string{"a/b/c.ts", "a/b/d.ts", "a/x.ts", "A/y.ts"})
	if cases["A/B/"] == nil || *cases["A/B/"] != "a/b/" {
		t.Errorf("directory case: %v", cases)
	}
	if cases["A/"] != nil {
		t.Error("two spellings of one folder fold to nil")
	}
	if got := entriesUnder([]string{"a/1", "b/2", "b/3", "c/4"}, "b/"); !reflect.DeepEqual(got, []string{"2", "3"}) {
		t.Errorf("entriesUnder: %v", got)
	}
	if got := entriesUnder([]string{"a/1"}, "z/"); len(got) != 0 {
		t.Errorf("entriesUnder of a missing folder: %v", got)
	}
}

func TestWindowsOrphanScript(t *testing.T) {
	roots := map[string]string{
		`C:\Program Files\Git\cmd\git.exe`:               `C:\Program Files\Git`,
		`C:\Program Files\Git\mingw64\bin\git.exe`:       `C:\Program Files\Git`,
		`C:\Program Files\Git\ucrt64\bin\git.exe`:        `C:\Program Files\Git`,
		`C:/Program Files/Git/bin/git.exe`:               `C:\Program Files\Git`,
		`C:\Users\me\scoop\apps\git\current\cmd\git.exe`: `C:\Users\me\scoop\apps\git\current`,
	}
	for executable, want := range roots {
		if got, ok := GitRootFromExecutable(executable); !ok || got != want {
			t.Errorf("GitRootFromExecutable(%q) = %q %v, want %q", executable, got, ok, want)
		}
	}
	for _, executable := range []string{`C:\git.exe`, `C:\cmd\git.exe`, `C:\tools\git.exe`} {
		if got, ok := GitRootFromExecutable(executable); ok {
			t.Errorf("GitRootFromExecutable(%q) = %q, want none", executable, got)
		}
	}
	script := BuildCleanupScript(42, timeFromMilliseconds(1700000000123), timeFromMilliseconds(1700000005000), `C:\Program Files\Git`)
	for _, want := range []string{
		`$root = 'c:\program files\git\'`,
		`$leader = 42; $endedAt = [datetime]'2023-11-14T22:13:25.000Z'`,
		`$known = @{ $leader = [datetime]'2023-11-14T22:13:20.123Z' }; $ended = @{ $leader = $endedAt }`,
		`for ($round = 0; $round -lt 5; $round++) {`,
		`New-Object Text.StringBuilder 32767;`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	if got := doubleQuotes("it's \u2018x"); got != "it''s \u2018\u2018x" {
		t.Errorf("doubleQuotes: %q", got)
	}
}

func TestChildEnvironment(t *testing.T) {
	t.Setenv("LOADWISE_TEST_DATABASE_URL", "postgres://secret")
	t.Setenv("PGPASSWORD", "secret")
	t.Setenv("LOADWISE_TEST_KEEP", "yes")
	overrides := jskit.NewMap[string, string]()
	overrides.Set("LOADWISE_TEST_KEEP", "overridden")
	overrides.Set("LOADWISE_TEST_NEW", "1")
	environment := ChildEnvironment(overrides)
	if environment.Has("LOADWISE_TEST_DATABASE_URL") || environment.Has("PGPASSWORD") {
		t.Error("connection variables must be left out")
	}
	if value, _ := environment.Get("LOADWISE_TEST_KEEP"); value != "overridden" {
		t.Errorf("override: %q", value)
	}
	if !environment.Has("LOADWISE_TEST_NEW") {
		t.Error("new override")
	}
}

func TestAtomicWrite(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "AGENTS.md")
	if err := WriteFileAtomic(target, "first", nil); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(target, "second", nil); err != nil {
		t.Fatal(err)
	}
	if contents, _ := os.ReadFile(target); string(contents) != "second" {
		t.Errorf("contents: %q", contents)
	}
	entries, _ := os.ReadDir(directory)
	if len(entries) != 1 {
		t.Errorf("a temporary file was left behind: %v", entries)
	}
	long := TemporarySibling(filepath.Join(directory, strings.Repeat("x", 300)))
	if !strings.HasPrefix(filepath.Base(long), ".loadwise-") || len(filepath.Base(long)) > maximumFilenameBytes {
		t.Errorf("a long name falls back to the short form: %q", long)
	}
	short := filepath.Base(TemporarySibling(target))
	if !strings.HasPrefix(short, ".AGENTS.md.") || !strings.HasSuffix(short, ".tmp") {
		t.Errorf("temporary name: %q", short)
	}
}

func TestListFiles(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		testRoot + "/proj/package.json":            &fstest.MapFile{Data: []byte("{}")},
		testRoot + "/proj/src/a.ts":                &fstest.MapFile{Data: []byte("a")},
		testRoot + "/proj/src/a.min.js":            &fstest.MapFile{Data: []byte("a")},
		testRoot + "/proj/src/build/inner.ts":      &fstest.MapFile{Data: []byte("a")},
		testRoot + "/proj/dist/out.js":             &fstest.MapFile{Data: []byte("a")},
		testRoot + "/proj/node_modules/x/index.js": &fstest.MapFile{Data: []byte("a")},
		testRoot + "/proj/docs/readme.md":          &fstest.MapFile{Data: []byte("a")},
		testRoot + "/proj/docs/skip/me.md":         &fstest.MapFile{Data: []byte("a")},
	}, true)
	// git is not on PATH (ENOENT): the inventory walks the folders.
	noGit := func(string) GitResult { return GitResult{Error: newNodeError("ENOENT", "spawn git", "git")} }
	var files []string
	var err error
	stopped, err := visitFiles(fileSystem, testRoot+"/proj", InventoryOptions{Exclude: []string{"docs/skip"}, Coverage: &InventoryCoverage{}, listWorkingTree: noGit},
		func(file string) bool {
			files = append(files, file)
			return false
		})
	if err != nil || stopped {
		t.Fatal(stopped, err)
	}
	jskit.SortStrings(files)
	want := []string{"docs/readme.md", "package.json", "src/a.ts", "src/build/inner.ts"}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("ListFiles = %v, want %v", files, want)
	}
}

func TestListFilesWithGitEntries(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		testRoot + "/proj/package.json": &fstest.MapFile{Data: []byte("{}")},
		testRoot + "/proj/src/a.ts":     &fstest.MapFile{Data: []byte("a")},
		testRoot + "/proj/src/b.ts":     &fstest.MapFile{Data: []byte("a")},
		testRoot + "/proj/src/c.map":    &fstest.MapFile{Data: []byte("a")},
	}, true)
	gitEntries := func(string) *model.GitEntries {
		return &model.GitEntries{
			Entries: []string{"package.json", "src/a.ts", "src/b.ts", "src/c.map", "src/gone.ts"},
			Links:   jskit.NewSet("src/b.ts"),
		}
	}
	coverage := &InventoryCoverage{}
	files, err := ListFiles(fileSystem, testRoot+"/proj", nil, nil, gitEntries, coverage)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"package.json", "src/a.ts"}; !reflect.DeepEqual(files, want) {
		t.Errorf("ListFiles = %v, want %v", files, want)
	}
	if !coverage.SkippedLink {
		t.Error("a link Git records must be noted as skipped")
	}
}

func TestReadBoundedSource(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		testRoot + "/proj/a.vue":   &fstest.MapFile{Data: []byte("<template/>")},
		testRoot + "/proj/bom.vue": &fstest.MapFile{Data: []byte("\xEF\xBB\xBFx")},
		testRoot + "/proj/big.vue": &fstest.MapFile{Data: []byte(strings.Repeat("x", MaxComponentSourceBytes+1))},
		testRoot + "/proj/dir/x":   &fstest.MapFile{Data: []byte("x")},
	}, true)
	if text, err := ReadBoundedSource(fileSystem, testRoot+"/proj/a.vue", "Vue"); err != nil || text != "<template/>" {
		t.Errorf("plain: %q %v", text, err)
	}
	raw := rawTestFS{FS: fileSystem, raw: map[string][]byte{testRoot + "/proj/bom.vue": []byte("\xEF\xBB\xBFx")}}
	if text, err := ReadBoundedSource(raw, testRoot+"/proj/bom.vue", "Vue"); err != nil || text != "\uFEFFx" {
		t.Errorf("a byte order mark stays in the text: %q %v", text, err)
	}
	_, err := ReadBoundedSource(fileSystem, testRoot+"/proj/big.vue", "Vue")
	if rangeError, ok := err.(*RangeError); !ok || rangeError.Message != "Vue source exceeds the 1 MiB size limit" {
		t.Errorf("oversized: %v", err)
	}
	if _, err := ReadBoundedSource(fileSystem, testRoot+"/proj/dir", "Vue"); err == nil || err.Error() != "Vue source is not a regular file" {
		t.Errorf("directory: %v", err)
	}
	if _, err := ReadBoundedSource(fileSystem, testRoot+"/proj/none.vue", "Vue"); ErrorCode(err) != "ENOENT" {
		t.Errorf("missing: %v", err)
	}
}

func TestParseJsonFile(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		testRoot + "/p/ok.json":   &fstest.MapFile{Data: []byte("\xEF\xBB\xBF{\"private\": true}")},
		testRoot + "/p/bad.json":  &fstest.MapFile{Data: []byte("{")},
		testRoot + "/p/tail.json": &fstest.MapFile{Data: []byte("{} x")},
	}, true)
	parsed, err := ParseJsonFile(fileSystem, testRoot+"/p/ok.json")
	if err != nil || !IsRecord(parsed) || parsed.(map[string]any)["private"] != true {
		t.Errorf("ok: %v %v", parsed, err)
	}
	for _, name := range []string{testRoot + "/p/bad.json", testRoot + "/p/tail.json", testRoot + "/p/missing.json"} {
		if _, err := ParseJsonFile(fileSystem, name); err == nil {
			t.Errorf("%s should fail", name)
		}
	}
	if IsRecord([]any{}) || IsRecord(nil) || IsRecord("x") {
		t.Error("IsRecord")
	}
}

func TestIsBuildOutputFolder(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		testRoot + "/r/package.json":     &fstest.MapFile{Data: []byte("{}")},
		testRoot + "/r/pkg/package.json": &fstest.MapFile{Data: []byte("{}")},
		testRoot + "/r/src/a.ts":         &fstest.MapFile{Data: []byte("")},
	}, true)
	for relative, want := range map[string]bool{"dist": true, "pkg/dist": true, "src/build": false, "src/other": false, "vendor": true} {
		if got := IsBuildOutputFolder(fileSystem, testRoot+"/r", relative); got != want {
			t.Errorf("IsBuildOutputFolder(%q) = %v, want %v", relative, got, want)
		}
	}
}

// rawTestFS is a file system that, like the engine's, can read the bytes as stored.
type rawTestFS struct {
	vfs.FS
	raw map[string][]byte
}

func (fileSystem rawTestFS) ReadFileBytes(path string) ([]byte, bool) {
	if bytes, ok := fileSystem.raw[path]; ok {
		return bytes, true
	}
	text, ok := fileSystem.FS.ReadFile(path)
	return []byte(text), ok
}

func TestDecodeUTF8Lossy(t *testing.T) {
	for input, want := range map[string]string{
		"plain":            "plain",
		"\xff\xff":         "\uFFFD\uFFFD",
		"a\xE2\x82":        "a\uFFFD",
		"\xE2\x82x":        "\uFFFDx",
		"\xED\xA0\x80":     "\uFFFD\uFFFD\uFFFD",
		"\xF0\x9F\x98\x80": "\U0001F600",
		"\xF0\x9F\x98":     "\uFFFD",
		"\xC0\x80":         "\uFFFD\uFFFD",
		"\xEF\xBB\xBFx":    "\uFEFFx",
		"\xE0\x80\x80":     "\uFFFD\uFFFD\uFFFD",
		"\xF4\x90\x80\x80": "\uFFFD\uFFFD\uFFFD\uFFFD",
	} {
		if got := decodeUTF8Lossy([]byte(input)); got != want {
			t.Errorf("decodeUTF8Lossy(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestParseJsonFileOrdered(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]any{
		testRoot + "/p/order.json": &fstest.MapFile{Data: []byte("{\"b\":1,\"2\":2,\"a\":{\"y\":1,\"x\":2},\"1\":3}")},
		testRoot + "/p/close.json": &fstest.MapFile{Data: []byte("{}}")},
	}, true)
	parsed, err := ParseJsonFileOrdered(fileSystem, testRoot+"/p/order.json")
	if err != nil {
		t.Fatal(err)
	}
	if keys := parsed.(*jskit.Map[string, any]).Keys(); !reflect.DeepEqual(keys, []string{"1", "2", "b", "a"}) {
		t.Errorf("keys = %v", keys)
	}
	if _, err := ParseJsonFile(fileSystem, testRoot+"/p/close.json"); err == nil {
		t.Error("text after the value must be rejected")
	}
	if _, err := ParseJsonFile(fileSystem, testRoot+"/p/missing.json"); ErrorCode(err) != "ENOENT" {
		t.Errorf("missing: %v", err)
	}
}

func TestReadTextOrEmptyKeepsByteOrderMark(t *testing.T) {
	fileSystem := rawTestFS{FS: vfstest.FromMap(map[string]any{testRoot + "/t/a.txt": &fstest.MapFile{Data: []byte("x")}}, true),
		raw: map[string][]byte{testRoot + "/t/a.txt": []byte("\xEF\xBB\xBFx\xff")}}
	if got := ReadTextOrEmpty(fileSystem, testRoot+"/t/a.txt"); got != "\uFEFFx\uFFFD" {
		t.Errorf("ReadTextOrEmpty = %q", got)
	}
	if got := ReadTextOrEmpty(fileSystem, testRoot+"/t/none.txt"); got != "" {
		t.Errorf("a missing file reads as empty, got %q", got)
	}
}

func TestIgnoredPathPatternFoldsAsJavaScript(t *testing.T) {
	for file, want := range map[string]bool{"a.MIN.JS": true, "a.min.mjs": true, "a.Map": true, "a.min.jſ": false, "a.mapx": false} {
		if got := minifiedOrMap.Test(file); got != want {
			t.Errorf("minifiedOrMap(%q) = %v, want %v", file, got, want)
		}
	}
}

func TestInvalidCharacterClassStaysLiteral(t *testing.T) {
	classes := GlobOptions{CharacterClasses: true}
	for pattern, matches := range map[string]map[string]bool{
		"[z-a]x":  {"[z-a]x": true, "ax": false},
		"[!]x":    {"[!]x": true, "ax": false},
		"[a-c]x":  {"bx": true, "dx": false, "/x": false},
		"[!a-c]x": {"dx": true, "bx": false, "/x": false},
		"[-a]x":   {"-x": true, "ax": true, "bx": false},
		"[\\d]x":  {"\\x": true, "dx": true, "1x": false},
	} {
		compiled := GlobExpression(pattern, classes)
		for text, want := range matches {
			if got := compiled.Test(text); got != want {
				t.Errorf("%q.Test(%q) = %v, want %v", pattern, text, got, want)
			}
		}
	}
}
