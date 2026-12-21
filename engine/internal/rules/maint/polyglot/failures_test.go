package polyglot

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeAstGrepVariable makes this test binary stand in for ast-grep; its value is what the fake does.
const fakeAstGrepVariable = "LOADWISE_TEST_FAKE_AST_GREP"

func TestMain(m *testing.M) {
	if behavior := os.Getenv(fakeAstGrepVariable); behavior != "" {
		os.Exit(fakeAstGrep(behavior))
	}
	os.Exit(m.Run())
}

// fakeAstGrep reports the files last to first: a syntax error in broken*, too large for big*, clean otherwise.
func fakeAstGrep(behavior string) int {
	if slices.Contains(os.Args, "--stdin") {
		_, _ = io.Copy(io.Discard, os.Stdin)
		return 1
	}
	files := os.Args[slices.Index(os.Args, "--")+1:]
	switch behavior {
	case "fail":
		return 3
	case "complain":
		fmt.Fprintln(os.Stderr, "ERROR: "+files[0]+": gone")
		return 0
	case "no summary":
		return 0
	}
	for _, file := range slices.Backward(files) {
		language := map[string]string{".py": "Python", ".go": "Go", ".java": "Java"}[filepath.Ext(file)]
		if strings.HasPrefix(file, "big") {
			fmt.Fprintf(os.Stderr, "sg: entity|file|%s: skipped=fileTooLarge\n", file)
			continue
		}
		if strings.HasPrefix(file, "broken") {
			fmt.Printf(`{"text":"(","range":{"byteOffset":{"start":0,"end":1},"start":{"line":0,"column":0},"end":{"line":0,"column":1}},`+
				`"file":%q,"language":%q,"ruleId":"syntax-error","message":"Syntax error."}`+"\n", file, language)
		}
		if behavior != "no result" {
			fmt.Fprintf(os.Stderr, "sg: entity|file|%s: language=%s,appliedRuleCount=1\n", file, language)
		}
	}
	fmt.Fprintln(os.Stderr, "sg: summary|file: scannedFileCount=1,skippedFileCount=0")
	return 0
}

// fakePackage is a package root whose ast-grep binary is this test binary.
func fakePackage(t *testing.T, behavior string) string {
	t.Helper()
	root := t.TempDir()
	cli := filepath.Join(root, "node_modules", "@ast-grep", "cli")
	platform := filepath.Join(root, "node_modules", filepath.FromSlash(platformPackage()))
	for _, directory := range []string{cli, platform} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "package.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	binary, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(platform, binaryFileName()), binary, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeAstGrepVariable, behavior)
	return root
}

func writeSources(t *testing.T, files []string) string {
	t.Helper()
	root := t.TempDir()
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(root, file), []byte("(\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func unparsableOf(t *testing.T, result Result) []unparsableFile {
	t.Helper()
	var analysis struct {
		Unparsable []unparsableFile `json:"unparsable"`
	}
	if err := json.Unmarshal(result.Analysis, &analysis); err != nil {
		t.Fatal(err)
	}
	return analysis.Unparsable
}

func TestSkippedFilesFollowInputOrder(t *testing.T) {
	files := []string{"broken-b.go", "broken-a.py", "clean.py", "big-c.go", "broken-c.java", "broken-a.go", "big-a.py", "broken-d.java"}
	result, err := Analyze(Request{Root: writeSources(t, files), Files: files, PackageRoot: fakePackage(t, "report")})
	if err != nil {
		t.Fatal(err)
	}
	want := []unparsableFile{
		{"broken-b.go", "broken-b.go:1:1 Syntax error."},
		{"broken-a.py", "broken-a.py:1:1 Syntax error."},
		{"big-c.go", "big-c.go: The file exceeds the Go parser size limit."},
		{"broken-c.java", "broken-c.java:1:1 Syntax error."},
		{"broken-a.go", "broken-a.go:1:1 Syntax error."},
		{"big-a.py", "big-a.py: The file exceeds the Python parser size limit."},
		{"broken-d.java", "broken-d.java:1:1 Syntax error."},
	}
	if got := unparsableOf(t, result); !slices.Equal(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestMissingAstGrepLeavesANote(t *testing.T) {
	result, err := Analyze(Request{Root: t.TempDir(), Files: []string{"a.py"}, PackageRoot: t.TempDir()})
	if err != nil || string(result.Analysis) != emptyAnalysis || !slices.Equal(result.Notes, []string{missingAstGrepNote}) {
		t.Fatalf("got %s, %v, %v", result.Analysis, result.Notes, err)
	}
}

func TestAstGrepThatCannotStartSkipsItsFiles(t *testing.T) {
	files := []string{"a.go", "b.py", "c.go"}
	result, err := Analyze(Request{Root: filepath.Join(t.TempDir(), "gone"), Files: files, PackageRoot: fakePackage(t, "report")})
	if err != nil {
		t.Fatal(err)
	}
	skipped := unparsableOf(t, result)
	if len(skipped) != len(files) {
		t.Fatalf("got %v", skipped)
	}
	for index, file := range files {
		if skipped[index].File != file || !strings.HasPrefix(skipped[index].ParseError, file+": could not start the ast-grep parser at ") ||
			!strings.HasSuffix(skipped[index].ParseError, " (ENOENT); a path over the platform limit can cause this") {
			t.Errorf("got %v", skipped[index])
		}
	}
}

func TestLargeGoRetryPastItsBudgetKeepsTheSizeError(t *testing.T) {
	files := []string{"big.go"}
	s := &scan{ctx: t.Context(), binary: os.Args[0], request: Request{Root: writeSources(t, files)}}
	s.largeGoOnce.Do(func() { s.largeGoDeadline = time.Now().Add(-time.Second) })
	output := &batchOutput{files: files, unverified: map[string]string{"big.go": "fileTooLarge"}, unverifiedOrder: files}
	if err := s.recordBatch(&language{Name: "Go", Parser: "Go"}, output); err != nil {
		t.Fatal(err)
	}
	want := unparsableFile{"big.go", "big.go: The file exceeds the Go parser size limit."}
	if len(s.unparsable) != 1 || s.unparsable[0] != want {
		t.Fatalf("got %v", s.unparsable)
	}
}

func TestParserFailuresEndTheCheck(t *testing.T) {
	files := []string{"a.py"}
	root := writeSources(t, files)
	for behavior, want := range map[string]string{
		"fail":       "Parser failed: 3",
		"complain":   "ERROR: a.py: gone",
		"no summary": "Parser omitted its scan summary.",
		"no result":  "No parser result for a.py",
	} {
		t.Run(behavior, func(t *testing.T) {
			_, err := Analyze(Request{Root: root, Files: files, PackageRoot: fakePackage(t, behavior)})
			if err == nil || err.Error() != want {
				t.Fatalf("got %v, want %s", err, want)
			}
		})
	}
	long := strings.Repeat("a", 15_000) + ".py"
	_, err := Analyze(Request{Root: root, Files: []string{long}, PackageRoot: fakePackage(t, "report")})
	if err == nil || err.Error() != "Input path exceeds the parser command size limit: "+long {
		t.Fatalf("got %.80v", err)
	}
}

// Without a writable temporary folder the retries still run, from stdin as in the JavaScript.
func TestRetriesSurviveAnUnwritableTemporaryFolder(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	files := []string{"broken-a.java", "broken-b.java"}
	root, packageRoot := writeSources(t, files), fakePackage(t, "report")
	for _, variable := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(variable, missing)
	}
	s := &scan{ctx: t.Context(), binary: resolveAstGrepBinary(packageRoot), request: Request{Root: root}}
	if s.scanBatchTemp("", files, map[string][]byte{}) != nil {
		t.Fatal("the temporary folder should be unusable")
	}
	result, err := Analyze(Request{Root: root, Files: files, PackageRoot: packageRoot})
	if err != nil || len(unparsableOf(t, result)) != len(files) {
		t.Fatalf("got %s, %v", result.Analysis, err)
	}
}
