package agentcmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// saveReview hands the report of a fix run in directory over, as the command does, and returns the saved file.
func saveReview(t *testing.T, state, directory string) string {
	t.Helper()
	before := savedReports(t, state)
	message := checkrun.ReviewFix(checkrun.Options{Cwd: directory, Getenv: os.Getenv}, directory,
		jsv.NewObject(jsv.Member{Key: "applied", Value: []any{}}))
	added := slices.DeleteFunc(savedReports(t, state), func(file string) bool { return slices.Contains(before, file) })
	if len(added) != 1 || !strings.HasPrefix(message, "Saved for this project.") {
		t.Fatalf("saved %q: %s", added, message)
	}
	return added[0]
}

func savedReports(t *testing.T, state string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(state, "loadwise", "review-history", "*.pending", "run-*", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func requireInbox(t *testing.T, name, directory string, expected ...string) {
	t.Helper()
	files, err := pendingReviews(directory)
	slices.Sort(files)
	slices.Sort(expected)
	if err != nil || !slices.Equal(files, expected) {
		t.Errorf("%s: %q, expected %q (%v)", name, files, expected, err)
	}
}

func nestedPackage(t *testing.T, root string) string {
	t.Helper()
	child := filepath.Join(root, "nested-package")
	writeFile(t, filepath.Join(child, "package.json"), "{}")
	return child
}

func TestInboxHoldsThePackagesOwnReports(t *testing.T) {
	root, state := project(t)
	child := nestedPackage(t, root)
	requireInbox(t, "nothing saved", root)
	if _, err := os.Stat(filepath.Join(state, "loadwise")); err == nil {
		t.Error("listing made a folder")
	}
	first, second, nested := saveReview(t, state, root), saveReview(t, state, root), saveReview(t, state, child)
	requireInbox(t, "project", root, first, second)
	requireInbox(t, "package", child, nested)
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	requireInbox(t, "after the reviewer removed one", root, second)
}

func TestInboxOfAWorkspaceEndsAtANestedRepository(t *testing.T) {
	root, state := project(t)
	child := nestedPackage(t, root)
	makeFolder(t, filepath.Join(root, ".git"))
	saved := saveReview(t, state, child)
	requireInbox(t, "repository", root, saved)
	requireInbox(t, "package", child, saved)
	makeFolder(t, filepath.Join(child, ".git"))
	requireInbox(t, "repository without the nested one", root)
	requireInbox(t, "nested repository", child)
}

func TestInboxOfAPackageStaysAfterARepositoryInboxAppears(t *testing.T) {
	root, state := project(t)
	child := nestedPackage(t, root)
	nested := saveReview(t, state, child)
	makeFolder(t, filepath.Join(root, ".git"))
	shared := saveReview(t, state, root)
	requireInbox(t, "package", child, nested, shared)
}

func makeFolder(t *testing.T, folder string) {
	t.Helper()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
}

// Whatever a prompt can point an agent at must be a report of this project that nobody replaced.
func TestInboxLeavesOutWhatIsNotItsOwnReport(t *testing.T) {
	root, state := project(t)
	child := nestedPackage(t, root)
	healthy, receipt, foreign := saveReview(t, state, root), saveReview(t, state, root), saveReview(t, state, child)
	event := func(directory string, report any) string {
		text, err := json.Marshal(map[string]any{"version": 1, "command": "check", "directory": directory, "report": report})
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	copied, err := os.ReadFile(foreign)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"a list as the report": event(root, []any{}), "a NUL in the folder": event(root+"\x00", map[string]any{}),
		"another package's report": string(copied), "broken JSON": "{",
	} {
		writeFile(t, receipt, text)
		requireInbox(t, name, root, healthy)
	}
	writeFile(t, receipt, event(root, map[string]any{}))
	requireInbox(t, "a report of its own again", root, healthy, receipt)
	if err := os.Link(receipt, filepath.Join(state, "second-name")); err != nil {
		t.Skip("no hard links here:", err)
	}
	requireInbox(t, "a report with a second name", root, healthy)
}

func TestInboxLeavesOutALinkedReportFolder(t *testing.T) {
	root, state := project(t)
	healthy := saveReview(t, state, root)
	// The folder behind the link holds a report of this very project, so only the link is wrong with it.
	outside := filepath.Join(state, "outside")
	text, err := os.ReadFile(healthy)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(outside, "report.json"), string(text))
	link := filepath.Join(filepath.Dir(filepath.Dir(healthy)), "run-1111111111111-abcdef")
	if runtime.GOOS == "windows" {
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
			t.Skipf("no junction: %s", output)
		}
	} else if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	requireInbox(t, "a linked folder", root, healthy)
}

func TestReplacedFileIsNotRead(t *testing.T) {
	folder := t.TempDir()
	inspected, other := filepath.Join(folder, "inspected"), filepath.Join(folder, "other")
	writeFile(t, inspected, "same length")
	writeFile(t, other, "other bytes")
	info, err := os.Lstat(inspected)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := readSame(inspected, info); err != nil || string(text) != "same length" {
		t.Errorf("%q, %v", text, err)
	}
	if text, err := readSame(other, info); err != nil || text != nil {
		t.Errorf("read %q (%v) from another file than the inspected one", text, err)
	}
}

// Fixing a finding changes its line, so only decisions that keep the code are questioned then.
func TestFixedFindingMayHaveAChangedLine(t *testing.T) {
	for status, warns := range map[string]bool{"fixed": false, "intentional": true} {
		gone := `{"checker":"rel","findings":[]}`
		reviewProject(t, true, map[string]string{
			"src/a.ts": reviewedSource, "after.json": gone,
			"report.json":   strings.Replace(savedReport, `"line":2`, `"line":2,"lineHash":"000000000000"`, 1),
			"outcomes.json": strings.Replace(savedOutcome, "false-positive", status, 1),
		})
		code, stdout, stderr := agent("verify", "--save", "--outcomes", "outcomes.json", "report.json", "after.json")
		if code != 0 || !strings.Contains(stdout, `"saved": 1`) || strings.Contains(stderr, "Not remembering") != warns {
			t.Error(status, code, stdout, stderr)
		}
	}
}
