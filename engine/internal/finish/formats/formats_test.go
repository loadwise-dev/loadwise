package formats

import (
	iofs "io/fs"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// memFS is an in-memory POSIX file system: files by absolute path; every parent directory exists.
type memFS map[string]string

func (m memFS) isDirectory(path string) bool {
	for file := range m {
		if strings.HasPrefix(file, strings.TrimSuffix(path, "/")+"/") {
			return true
		}
	}
	return false
}

func (m memFS) Exists(path string) bool { _, ok := m[path]; return ok || m.isDirectory(path) }
func (m memFS) IsFile(path string) bool { _, ok := m[path]; return ok }
func (m memFS) Realpath(path string) (string, error) {
	if m.Exists(path) {
		return path, nil
	}
	return "", iofs.ErrNotExist
}
func (m memFS) Readlink(string) (string, bool, error) { return "", false, nil }
func (m memFS) ReadSource(path string, maxSize int64) ([]byte, bool, error) {
	text, ok := m[path]
	if !ok {
		return nil, false, iofs.ErrNotExist
	}
	if int64(len(text)) > maxSize {
		return nil, false, nil
	}
	return []byte(text), true, nil
}

func parseObject(t *testing.T, text string) *jsv.Object {
	t.Helper()
	value, err := jsv.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return value.(*jsv.Object)
}

func TestPosixRepositoryPaths(t *testing.T) {
	fileSystem := memFS{
		"/repo/.git/HEAD":              "ref",
		"/repo/package.json":           "{}",
		"/repo/app/package.json":       "{}",
		"/repo/app/src/a.ts":           "let a = 1;\n",
		"/repo/app/src/back\\slash.ts": "x\n",
	}
	report := parseObject(t, `{"findings":[
		{"file":"src/a.ts","line":1,"column":1,"ruleId":"r","message":"Change it. Now.","fix":{"changes":[{"file":"src/a.ts","line":1,"before":"let a = 1;","after":"const a = 1;"}]}},
		{"ruleId":"r","message":"No file"},
		{"file":"src/back\\slash.ts","line":1,"ruleId":"r","message":"Odd name"}]}`)
	entries := []Entry{{Pillar: "maintainability", Root: "/repo/app", Report: report}}
	host := Host{FS: fileSystem, Cwd: "/elsewhere", Windows: false}

	github, err := Render("github", entries, host)
	if err != nil {
		t.Fatal(err)
	}
	want := "::warning file=app/src/a.ts,line=1,col=1,title=r::Change it. Now.\n" +
		"::warning file=app/package.json,line=1,title=r::No file\n" +
		"::warning file=app/src/back\\slash.ts,line=1,col=1,title=r::Odd name"
	if github != want {
		t.Errorf("github:\n%s\nwant:\n%s", github, want)
	}

	editor, err := Render("editor", entries, host)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(editor, "loadwise | 1 | 1 | warning | r | Change it. Now. | /repo/app/src/a.ts") ||
		!strings.Contains(editor, `Loadwise cannot link "/repo/app/src/back\\slash.ts":1 (r): Odd name`) {
		t.Errorf("editor:\n%s", editor)
	}

	sarif, err := Render("sarif", entries, host)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{
		`"id": "loadwise/maintainability/app/"`,
		`"uri": "app/src/a.ts"`,
		`"endColumn": 3`,
		`"text": "cons"`,
		`"loadwiseLocation": "fallback"`,
	} {
		if !strings.Contains(sarif, part) {
			t.Errorf("sarif lacks %q:\n%s", part, sarif)
		}
	}
}

func TestGitlabSameLineFingerprints(t *testing.T) {
	host := Host{FS: memFS{
		"/repo/.git/HEAD":     "ref",
		"/repo/ui/page.html":  "<img><img>",
		"/repo/web/page.html": "<img><img>",
	}, Cwd: "/repo"}
	report := parseObject(t, `{"findings":[
		{"file":"page.html","line":1,"column":6,"ruleId":"missing-alt","message":"Missing alt"},
		{"file":"page.html","line":1,"column":2,"ruleId":"missing-alt","message":"Missing alt"},
		{"file":"page.html","line":1,"column":1,"ruleId":"missing-alt","message":"Missing alt","id":"provided"}
	]}`)
	unique := parseObject(t, `{"findings":[
		{"file":"page.html","line":1,"column":6,"ruleId":"missing-alt","message":"Missing alt"},
		{"file":"page.html","line":1,"ruleId":"missing-alt","message":"Other"}
	]}`)
	output, err := Render("gitlab", []Entry{
		{Pillar: "accessibility", Root: "/repo/ui", Report: report},
		{Pillar: "accessibility", Root: "/repo/web", Report: unique},
	}, host)
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsv.Parse(output)
	if err != nil {
		t.Fatal(err)
	}
	rows := value.([]any)
	if len(rows) != 5 {
		t.Fatalf("expected five findings, got %d", len(rows))
	}
	// These inputs match the TypeScript formatter's compatibility test.
	legacy := sha256Hex(`["accessibility","ui/page.html","missing-alt",1,"Missing alt"]`)
	want := []string{
		sha256Hex(`["` + legacy + `",6]`),
		legacy,
		"provided",
		sha256Hex(`["accessibility","web/page.html","missing-alt",1,"Missing alt"]`),
		sha256Hex(`["accessibility","web/page.html","missing-alt",1,"Other"]`),
	}
	for index, expected := range want {
		if got := rows[index].(*jsv.Object).Str("fingerprint"); got != expected {
			t.Errorf("row %d fingerprint = %q, want %q", index, got, expected)
		}
	}
}

func TestSarifOmitsUnsafeReplacementWithoutReviewFlag(t *testing.T) {
	host := Host{FS: memFS{"/work/source.ts": "old\n"}, Cwd: "/work"}
	report := parseObject(t, `{"findings":[
		{"file":"source.ts","ruleId":"example","message":"Review this change","fix":{"safety":"unsafe",
			"changes":[{"file":"source.ts","line":1,"before":"old","after":"new"}]}}]}`)
	output, err := Render("sarif", []Entry{{Pillar: "performance", Root: "/work", Report: report}}, host)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "Review this change") || strings.Contains(output, `"fixes"`) {
		t.Fatalf("expected the finding without a replacement: %s", output)
	}
}

func TestMissingRepositoryFallsBackToTheScanDirectory(t *testing.T) {
	host := Host{FS: memFS{"/work/src/x.ts": ""}, Cwd: "/work", Windows: false}
	report := parseObject(t, `{"findings":[{"file":"src/x.ts","line":3,"ruleId":"r","message":"m"}]}`)
	markdown, err := Render("markdown", []Entry{{Pillar: "performance", Root: ".", Report: report}}, host)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(markdown, "| performance | src/x.ts:3 | r | warning | m |") {
		t.Errorf("markdown:\n%s", markdown)
	}
}

func TestMarkupEscaping(t *testing.T) {
	if got := markdownCell("a|b\r\n\nc @me #1 #x `x` [y] _z_ *w* \\ <&>\"'"); got !=
		"a&#124;b c &#64;me &#35;1 #x &#96;x&#96; &#91;y&#93; &#95;z&#95; &#42;w&#42; &#92; &lt;&amp;&gt;&quot;&apos;" {
		t.Errorf("markdownCell = %q", got)
	}
	if got := escapeMarkup("a\x01\tb\uFFFE"); got != "a\uFFFD\tb\uFFFD" {
		t.Errorf("escapeMarkup = %q", got)
	}
	if got := attribute("a\nb\r\tc"); got != "a&#10;b&#13;&#9;c" {
		t.Errorf("attribute = %q", got)
	}
}

func TestEditorFields(t *testing.T) {
	if got := matcherField("a | b |"); got != "a |\u2009b |\u2009" {
		t.Errorf("matcherField = %q", got)
	}
	if got := singleLine("a\rb\x1b\u202Ed"); got != "a\uFFFDb\uFFFD\uFFFDd" {
		t.Errorf("singleLine = %q", got)
	}
	if got := singleLine("a\nb\tc\u2028d"); got != "a b c d" {
		t.Errorf("singleLine = %q", got)
	}
}

func TestFirstSentence(t *testing.T) {
	for message, want := range map[string]string{
		"One. Two.":        "One.",
		"v1.2 is old! Yes": "v1.2 is old!",
		"No end":           "",
		"Ends here?":       "Ends here?",
		"Line.\nNext":      "Line.",
	} {
		if got, _ := firstSentence(message); got != want {
			t.Errorf("firstSentence(%q) = %q, want %q", message, got, want)
		}
	}
}

func TestGithubAnnotationLimit(t *testing.T) {
	var findings []string
	for index := 0; index < 13; index++ {
		findings = append(findings, `{"ruleId":"r","message":"m","contextualReason":"c"}`)
	}
	report := parseObject(t, `{"findings":[`+strings.Join(findings, ",")+`]}`)
	host := Host{FS: memFS{"/r/package.json": "{}"}, Cwd: "/r"}
	output, err := Render("github", []Entry{{Pillar: "performance", Root: "/r", Report: report}}, host)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(output, "\n")
	if len(lines) != 10 || lines[0] != "::notice file=package.json,line=1,title=r::m" ||
		!strings.HasPrefix(lines[9], "::notice title=loadwise::4 more annotations are not shown") {
		t.Errorf("github:\n%s", output)
	}
}

type observedPaths struct {
	memFS
	sources []string
}

func (files *observedPaths) Realpath(path string) (string, error) {
	if strings.HasSuffix(path, ".ts") {
		files.sources = append(files.sources, path)
	}
	return files.memFS.Realpath(path)
}

func TestGithubResolvesOnlyVisibleAnnotations(t *testing.T) {
	files := &observedPaths{memFS: memFS{"/repo/.git/HEAD": "ref", "/repo/priority.ts": ""}}
	var findings []any
	const warningLimit = 10
	for index := range warningLimit * 2 {
		file := strconv.Itoa(index) + ".ts"
		files.memFS["/repo/"+file] = ""
		findings = append(findings, object(member("file", file), member("ruleId", "source"), member("message", "Source")))
	}
	findings = append(findings, object(member("file", "priority.ts"), member("ruleId", "priority"), member("message", "Important"), member("impactLevel", "high")))
	report := object(member("findings", findings), member("skippedFiles", []any{object(member("file", "skip.ts"), member("reason", "Skipped"))}))
	host := Host{FS: files, Cwd: "/repo"}
	output, err := Render("github", []Entry{{Pillar: "performance", Root: "/repo", Report: report}}, host)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(output, "::warning file=priority.ts,") || !strings.Contains(output, "12 more annotations are not shown") {
		t.Fatalf("wrong priority or omitted count:\n%s", output)
	}
	if !strings.Contains(output, "--format json instead of --format github") || strings.Contains(output, "job summary") {
		t.Errorf("missing standalone CLI guidance for omitted annotations:\n%s", output)
	}
	if len(files.sources) != warningLimit {
		t.Errorf("resolved %d source paths for %d displayed warnings", len(files.sources), warningLimit)
	}
}

func TestResolveFormat(t *testing.T) {
	if format, err := ResolveFormat("", true, false); format != "json" || err != nil {
		t.Errorf("json alias: %q %v", format, err)
	}
	if _, err := ResolveFormat("html", false, false); err == nil || err.Error() != "--format must be text, json, sarif, github." {
		t.Errorf("html outside check: %v", err)
	}
	if _, err := ResolveFormat("sarif", true, true); err == nil || err.Error() != "--json cannot be combined with --format sarif." {
		t.Errorf("json with sarif: %v", err)
	}
}
