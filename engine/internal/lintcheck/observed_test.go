package lintcheck

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// syntheticViolations runs the gate over one package made of the given files and lists what it reports.
func syntheticViolations(t *testing.T, folder string, files map[string]string, allowances []Allowance) (found []string, stale []Allowance) {
	t.Helper()
	directory := t.TempDir()
	for name, source := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	violations, stale, err := CheckRecorded([]Package{{ImportPath: ModulePath + "/" + folder, Dir: directory}}, allowances)
	if err != nil {
		t.Fatal(err)
	}
	for _, violation := range violations {
		found = append(found, violation.File+":"+strconv.Itoa(violation.Line)+" "+violation.Symbol)
	}
	return found, stale
}

func expectFound(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

const readingSource = `package sample

import (
	disk "os"
	"os/exec"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func use() {
	_, _ = disk.ReadFile("file")
	start := exec.Command
	_ = start
	_ = osvfs.FS()
	disk.Exit(0)
}
`

func TestCheckRecordedReportsCallsAndReferencesThroughAliases(t *testing.T) {
	found, _ := syntheticViolations(t, "internal/sample", map[string]string{"read.go": readingSource}, nil)
	expectFound(t, found, "internal/sample/read.go:10 os.ReadFile", "internal/sample/read.go:11 exec.Command",
		"internal/sample/read.go:13 osvfs.FS")
}

func TestCheckRecordedReportsGitInventoryCommandOutsidePlanner(t *testing.T) {
	const source = "package sample\nimport git \"" + ModulePath + "/internal/shared/system\"\nvar command = git.GitInventoryCommand\n"
	found, _ := syntheticViolations(t, "internal/sample", map[string]string{"git.go": source}, allowedUnrecorded)
	expectFound(t, found, "internal/sample/git.go:3 system.GitInventoryCommand")
}

func TestCheckRecordedReportsDotImports(t *testing.T) {
	found, _ := syntheticViolations(t, "internal/sample", map[string]string{"dot.go": "package sample\n\nimport . \"os\"\n"}, nil)
	expectFound(t, found, "internal/sample/dot.go:3 os")
}

func TestCheckRecordedReadsEveryOperatingSystemButNoTests(t *testing.T) {
	source := "package sample\n\nimport \"os\"\n\nvar _ = os.Stat\n"
	found, _ := syntheticViolations(t, "internal/sample", map[string]string{
		"disk_linux.go": source, "disk_windows.go": source, "disk_test.go": source,
	}, nil)
	expectFound(t, found, "internal/sample/disk_linux.go:5 os.Stat", "internal/sample/disk_windows.go:5 os.Stat")
}

func TestCheckRecordedAllowsFilesAndFoldersAndReportsStaleEntries(t *testing.T) {
	unused := Allowance{Path: "internal/sample/read.go", Symbol: "os.Open", Reason: "unused"}
	found, stale := syntheticViolations(t, "internal/sample", map[string]string{"read.go": readingSource},
		[]Allowance{{Path: "internal/sample/read.go", Symbol: "os.ReadFile", Reason: "used"}, unused})
	expectFound(t, found, "internal/sample/read.go:11 exec.Command", "internal/sample/read.go:13 osvfs.FS")
	if !slices.Equal(stale, []Allowance{unused}) {
		t.Fatalf("stale entries %v", stale)
	}
	found, stale = syntheticViolations(t, "internal/sample/deeper", map[string]string{"read.go": readingSource},
		[]Allowance{{Path: "internal/sample", Reason: "a folder"}})
	if len(found) != 0 || len(stale) != 0 {
		t.Fatalf("found %q, stale %v", found, stale)
	}
}

func TestCheckRecordedSkipsTheRecordingPackages(t *testing.T) {
	for _, folder := range []string{"internal/observed", "internal/replay", "internal/lintcheck/deeper"} {
		found, _ := syntheticViolations(t, folder, map[string]string{"read.go": readingSource}, nil)
		expectFound(t, found)
	}
	found, _ := syntheticViolations(t, "internal/replayer", map[string]string{"read.go": readingSource}, nil)
	if len(found) == 0 {
		t.Fatal("only the recording packages are exempt")
	}
}

func TestCheckRecordedReportsOutputPastTheResultInTheEngine(t *testing.T) {
	const printing = "package sample\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc use() {\n\tfmt.Fprintln(os.Stderr, fmt.Sprint(1))\n\tfmt.Println()\n}\n"
	found, _ := syntheticViolations(t, "internal/sample", map[string]string{"print.go": printing}, nil)
	expectFound(t, found, "internal/sample/print.go:9 os.Stderr", "internal/sample/print.go:10 fmt.Println")
	found, _ = syntheticViolations(t, "third_party/astrocompiler", map[string]string{"print.go": printing}, nil)
	expectFound(t, found, "third_party/astrocompiler/print.go:9 os.Stderr", "third_party/astrocompiler/print.go:10 fmt.Println")
	found, _ = syntheticViolations(t, "cmd/sample", map[string]string{"print.go": printing}, nil)
	expectFound(t, found)
}

func TestCheckRecordedReportsAProcessMadeWithoutACall(t *testing.T) {
	const starting = `package sample

import "os/exec"

func use(given *exec.Cmd) error {
	var kept []*exec.Cmd
	kept = append(kept, given)
	made := exec.Cmd{Path: "git"}
	var empty exec.Cmd
	_ = new(exec.Cmd)
	_ = empty
	return made.Run()
}
`
	found, _ := syntheticViolations(t, "internal/sample", map[string]string{"start.go": starting}, nil)
	expectFound(t, found, "internal/sample/start.go:8 exec.Cmd", "internal/sample/start.go:9 exec.Cmd", "internal/sample/start.go:10 exec.Cmd")
}

func TestCheckRecordedReportsWhatNoRecordCanHold(t *testing.T) {
	const asking = `package sample

import (
	"net"
	"net/http"
	"os/user"
)

func use() {
	_ = net.ParseIP("127.0.0.1")
	_, _ = net.Dial("tcp", "example.invalid:80")
	_, _ = http.Get("http://example.invalid")
	_, _ = user.Current()
}
`
	found, _ := syntheticViolations(t, "internal/sample", map[string]string{"ask.go": asking}, nil)
	expectFound(t, found, "internal/sample/ask.go:5 net/http", "internal/sample/ask.go:6 os/user", "internal/sample/ask.go:11 net.Dial")
}

func TestCheckRecordedReportsClockReadsWhereFindingsAndReportTextAreMade(t *testing.T) {
	const timing = `package sample

import (
	clock "time"
)

const budget = 2 * clock.Second

func use(started clock.Time) clock.Duration {
	now := clock.Now
	_ = clock.Until(now())
	return clock.Since(started) + budget
}
`
	for _, folder := range []string{"internal/rules/perf/sample", "internal/finish", "internal/shared/system"} {
		found, _ := syntheticViolations(t, folder, map[string]string{"age.go": timing}, nil)
		file := folder + "/age.go"
		expectFound(t, found, file+":10 time.Now", file+":11 time.Until", file+":12 time.Since")
		found, _ = syntheticViolations(t, folder, map[string]string{"dot.go": "package sample\n\nimport . \"time\"\n"}, nil)
		expectFound(t, found, folder+"/dot.go:3 time")
		found, stale := syntheticViolations(t, folder, map[string]string{"age.go": timing}, []Allowance{
			{Path: file, Symbol: "time.Now", Reason: "a budget"}, {Path: file, Symbol: "time.Until", Reason: "a budget"},
		})
		expectFound(t, found, file+":12 time.Since")
		if len(stale) != 0 {
			t.Errorf("stale entries %v", stale)
		}
	}
	// What times the run without deciding its output may read the clock.
	for _, folder := range []string{"internal/plan", "internal/checkrun", "cmd/loadwise-engine", "internal/sharedness"} {
		found, _ := syntheticViolations(t, folder, map[string]string{"age.go": timing, "dot.go": "package sample\n\nimport . \"time\"\n"}, nil)
		expectFound(t, found)
	}
}

func TestCheckRecordedReadsTheCompilerForReadsButNotForOutput(t *testing.T) {
	const reading = "package sample\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc use() {\n\tfmt.Println()\n\t_, _ = os.ReadFile(\"file\")\n}\n"
	found, _ := syntheticViolations(t, "internal/tsgo/sample", map[string]string{"read.go": reading}, nil)
	expectFound(t, found, "internal/tsgo/sample/read.go:10 os.ReadFile")
}

func TestBinaryReadsOnlyThroughObserved(t *testing.T) {
	packages, unreviewed, err := RecordedDependencies(os.Getenv("LOADWISE_GO"), "../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, module := range unreviewed {
		t.Errorf("the binary links a module nobody looked at: %s: %s", module, moduleReason)
	}
	violations, stale, err := CheckRecorded(packages, allowedUnrecorded)
	if err != nil {
		t.Fatal(err)
	}
	report(t, "disk reads and child processes that bypass internal/observed", violations)
	for _, allowance := range stale {
		t.Errorf("stale allowlist entry: %s %s", allowance.Path, allowance.Symbol)
	}
	if len(violations) > 0 {
		t.Fail()
	}
}
