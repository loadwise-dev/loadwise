package files

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// The fixtures are built in a temporary folder by each test. testdata/expected.json holds what Node's listFiles
// answered for the same steps.
type fixture struct {
	Name     string        `json:"name"`
	Symlinks bool          `json:"symlinks"`
	Steps    []fixtureStep `json:"steps"`
	Cases    []fixtureCase `json:"cases"`
}

type fixtureStep struct {
	Op     string   `json:"op"`
	Path   string   `json:"path"`
	Text   string   `json:"text"`
	Target string   `json:"target"`
	Dir    string   `json:"dir"`
	Args   []string `json:"args"`
}

type fixtureCase struct {
	Root            string   `json:"root"`
	Exclude         []string `json:"exclude"`
	IgnoredFiles    []string `json:"ignoredFiles"`
	IgnoredSubtrees []string `json:"ignoredSubtrees"`
	NoCoverage      bool     `json:"noCoverage"`
}

type fixtureResult struct {
	Files        []string      `json:"files"`
	SkippedLink  bool          `json:"skippedLink"`
	SkippedFiles []SkippedFile `json:"skippedFiles"`
	Calls        [][2]any      `json:"calls"`
	Error        string        `json:"error"`
}

func readJSON(t *testing.T, name string, value any) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(text, value); err != nil {
		t.Fatal(err)
	}
}

func runCommand(t *testing.T, directory, name string, args ...string) string {
	t.Helper()
	command := exec.Command(name, args...)
	command.Dir = directory
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// build runs the steps in root and reports false when the platform cannot create a step's link. Outside Windows a
// junction is a symbolic link and a denied folder has no permissions; the case is skipped where that lock has no effect.
func build(t *testing.T, root string, steps []fixtureStep) bool {
	t.Helper()
	for _, step := range steps {
		target := filepath.Join(root, filepath.FromSlash(step.Path))
		switch step.Op {
		case "write":
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(step.Text), 0o644); err != nil {
				t.Fatal(err)
			}
		case "mkdir":
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
		case "remove":
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
		case "git":
			folder := filepath.Join(root, filepath.FromSlash(step.Dir))
			runCommand(t, folder, "git", step.Args...)
			// The recorded listings match ignore patterns without case, as Git does on Windows.
			if runtime.GOOS != "windows" && step.Args[0] == "init" {
				runCommand(t, folder, "git", "config", "core.ignorecase", "true")
			}
		case "junction":
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			linked := filepath.Join(root, filepath.FromSlash(step.Target))
			if runtime.GOOS == "windows" {
				runCommand(t, root, "cmd", "/c", "mklink", "/J", target, linked)
			} else if err := os.Symlink(linked, target); err != nil {
				t.Fatal(err)
			}
		case "symlink":
			if err := os.Symlink(filepath.FromSlash(step.Target), target); err != nil {
				return false
			}
		case "linkentry":
			object := runCommand(t, root, "git", "hash-object", "-w", step.Path)
			runCommand(t, root, "git", "update-index", "--add", "--cacheinfo", "120000,"+object+","+step.Path)
		case "deny":
			denyListing(t, target)
			if _, err := readDir(target); err == nil {
				t.Skip("this account lists a folder it was denied (an administrator or root)")
			}
		default:
			t.Fatalf("unknown step %q", step.Op)
		}
	}
	return true
}

func denyListing(t *testing.T, folder string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		runCommand(t, folder, "icacls", folder, "/deny", "*S-1-1-0:(RD)")
		t.Cleanup(func() { exec.Command("icacls", folder, "/remove:d", "*S-1-1-0").Run() })
		return
	}
	if err := os.Chmod(folder, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(folder, 0o755) })
}

// posixListing is what Node answers on macOS and Linux for a listing recorded on Windows: skipped folders use slashes
// and are refused with EACCES, and Git lists a linked folder as the link itself, without a trailing slash. Calls are
// sorted because a walk follows the file system's name order, which differs.
func posixListing(recorded fixtureResult, steps []fixtureStep) fixtureResult {
	for index, skipped := range recorded.SkippedFiles {
		recorded.SkippedFiles[index] = SkippedFile{
			File:   strings.ReplaceAll(skipped.File, `\`, "/"),
			Reason: strings.Replace(skipped.Reason, "(EPERM)", "(EACCES)", 1),
		}
	}
	for index, call := range recorded.Calls {
		for _, step := range steps {
			if step.Op == "junction" && call[0] == step.Path+"/" {
				recorded.Calls[index][0] = step.Path
			}
		}
	}
	sortCalls(recorded.Calls)
	return recorded
}

func sortCalls(calls [][2]any) {
	slices.SortFunc(calls, func(left, right [2]any) int {
		return strings.Compare(fmt.Sprint(left), fmt.Sprint(right))
	})
}

func TestPosixListing(t *testing.T) {
	recorded := fixtureResult{
		SkippedFiles: []SkippedFile{{File: `<root>\sub\locked`, Reason: "Could not list directory (EPERM)"}},
		Calls:        [][2]any{{"b", false}, {"a/junction/", false}},
	}
	want := fixtureResult{
		SkippedFiles: []SkippedFile{{File: "<root>/sub/locked", Reason: "Could not list directory (EACCES)"}},
		Calls:        [][2]any{{"a/junction", false}, {"b", false}},
	}
	got := posixListing(recorded, []fixtureStep{{Op: "junction", Path: "a/junction"}})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func normalizeRoot(text, root string) string {
	spellings := []string{root}
	if real, err := realpathNative(root); err == nil {
		spellings = append(spellings, real)
	}
	for _, spelling := range spellings {
		text = strings.ReplaceAll(strings.ReplaceAll(text, spelling, "<root>"), filepath.ToSlash(spelling), "<root>")
	}
	return text
}

func listFixture(root string, options fixtureCase, tree *WorkingTree) fixtureResult {
	result := fixtureResult{Calls: [][2]any{}, SkippedFiles: []SkippedFile{}}
	ignoredFiles, ignoredSubtrees := jskit.SetOf(options.IgnoredFiles...), jskit.SetOf(options.IgnoredSubtrees...)
	var coverage *Coverage
	if !options.NoCoverage {
		coverage = &Coverage{}
	}
	files, err := List(filepath.Join(root, filepath.FromSlash(options.Root)), Options{
		Exclude: options.Exclude,
		IsIgnored: func(file string, subtree bool) bool {
			result.Calls = append(result.Calls, [2]any{file, subtree})
			if subtree {
				return ignoredSubtrees[file]
			}
			return ignoredFiles[file]
		},
		Coverage: coverage,
		Shared:   tree,
	})
	if err != nil {
		return fixtureResult{Error: normalizeRoot(err.Error(), root)}
	}
	result.Files = files
	if coverage != nil {
		result.SkippedLink = coverage.SkippedLink
		for _, skipped := range coverage.SkippedFiles {
			result.SkippedFiles = append(result.SkippedFiles, SkippedFile{File: normalizeRoot(skipped.File, root), Reason: skipped.Reason})
		}
	}
	return result
}

func TestFixtures(t *testing.T) {
	var fixtures []fixture
	readJSON(t, "fixtures.json", &fixtures)
	var expected map[string]json.RawMessage
	readJSON(t, "expected.json", &expected)
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			var want []fixtureResult
			if err := json.Unmarshal(expected[fixture.Name], &want); err != nil {
				t.Skipf("no Node listing: %s", expected[fixture.Name])
			}
			// macOS reaches its temporary folder through a link, which would leave half a path beside <root>.
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if !build(t, root, fixture.Steps) {
				t.Skip("this platform cannot create the fixture's links")
			}
			for _, gitUntracked := range []bool{false, true} {
				for index, options := range fixture.Cases {
					tree := NewWorkingTree()
					tree.GitUntracked = gitUntracked
					got := listFixture(root, options, tree)
					if want[index].Error != "" || got.Error != "" {
						if got.Error != want[index].Error {
							t.Errorf("case %d (git %v): error %q, Node %q", index, gitUntracked, got.Error, want[index].Error)
						}
						continue
					}
					want[index].Calls = normalizeCalls(want[index].Calls)
					if runtime.GOOS != "windows" {
						want[index] = posixListing(want[index], fixture.Steps)
						sortCalls(got.Calls)
					}
					if !reflect.DeepEqual(got, want[index]) {
						t.Errorf("case %d (git %v):\n got %+v\nwant %+v", index, gitUntracked, got, want[index])
					}
				}
			}
		})
	}
}

func normalizeCalls(calls [][2]any) [][2]any {
	if calls == nil {
		return [][2]any{}
	}
	return calls
}
