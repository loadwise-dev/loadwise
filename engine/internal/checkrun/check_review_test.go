package checkrun

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestRealPathsFollowWhatTheSystemResolves(t *testing.T) {
	project := t.TempDir()
	junction, outside := filepath.Join(project, "linked"), filepath.Join(t.TempDir(), "outside")
	resolve := nativeRealpath
	defer func() { nativeRealpath = resolve }()
	// A junction cannot be made here; filepath.EvalSymlinks would return it unchanged.
	nativeRealpath = func(path string) (string, error) {
		if path == junction {
			return outside, nil
		}
		return resolve(path)
	}
	if real, ok := realpath(junction); !ok || real != outside {
		t.Fatalf("realpath = %q, %v; want %q", real, ok, outside)
	}
	if real, err := (osFS{}).Realpath(junction); err != nil || real != outside {
		t.Fatalf("osFS.Realpath = %q, %v; want %q", real, err, outside)
	}
}

func TestHashVerdictLineFollowsJavaScriptWhitespace(t *testing.T) {
	want := hashVerdictLine("const value = 1;")
	for _, line := range []string{"\uFEFFconst value = 1;", "const\u00a0value\v=\u3000 1;\u2028"} {
		if got := hashVerdictLine(line); got != want {
			t.Errorf("hashVerdictLine(%q) = %s, want %s", line, got, want)
		}
	}
}

func TestVerdictCandidatesKeepTheOrderTheirKeysWereSet(t *testing.T) {
	directory := t.TempDir()
	var want []string
	var outcomes []reviewOutcome
	for _, hash := range []string{"h01", "h02", "h03", "h04", "h05", "h06", "h07", "h08", "h09", "h10"} {
		want = append(want, hash)
		outcomes = append(outcomes, reviewOutcome{RuleID: "rule", RootFile: "a.ts", LineHash: hash, Status: "intentional", Evidence: "Unchanged fixture " + hash})
	}
	writeReviewFile(t, directory, "1700000000000-00000000000000000001-00000000-0000-0000-0000-000000000000.review.json", outcomes)
	stores := loadVerdictStores([]historyStorage{{root: directory, directory: directory}})
	var got []string
	for _, outcome := range stores[0].byFile["rule\x00a.ts"] {
		got = append(got, outcome.LineHash)
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
}

func TestProjectRootWalkStopsAtTheTemporaryFolder(t *testing.T) {
	temporary := t.TempDir()
	nested := filepath.Join(temporary, "scratch", "src")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	// A stray manifest in the temporary folder does not make it a project.
	if err := os.WriteFile(filepath.Join(temporary, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := testStateEnv(t.TempDir())
	temporaryName := "TMPDIR"
	if runtime.GOOS == "windows" {
		temporaryName = "TEMP"
	}
	guard := newVerdictGuard(func(name string) string {
		if name == temporaryName {
			return temporary
		}
		return state(name)
	}, testFlavor())
	if got, want := guard.findProjectRoot(nested), guard.flavor.Resolve(nested); got != want {
		t.Fatalf("project root = %q, want %q", got, want)
	}
}

func TestDiagnosticOffsetCountsUTF16Columns(t *testing.T) {
	text := "const é😀 = () => { bad(); };\n"
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, text, core.ScriptKindTS)
	// The column an editor reports: 1-based, in UTF-16 code units (é is one, the emoji two).
	column := len("const e__ = () => { ") + 1
	offset, ok := diagnosticOffset(source, 1, column, true)
	if !ok || !strings.HasPrefix(text[offset:], "bad") {
		t.Fatalf("offset = %d (%q)", offset, text[offset:])
	}
}
