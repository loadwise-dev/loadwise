package files

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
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

// build runs the steps in root and reports false when the platform cannot create a step's link.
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
			runCommand(t, filepath.Join(root, filepath.FromSlash(step.Dir)), "git", step.Args...)
		case "junction":
			if runtime.GOOS != "windows" {
				return false
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			runCommand(t, root, "cmd", "/c", "mklink", "/J", target, filepath.Join(root, filepath.FromSlash(step.Target)))
		case "symlink":
			if err := os.Symlink(filepath.FromSlash(step.Target), target); err != nil {
				return false
			}
		case "linkentry":
			object := runCommand(t, root, "git", "hash-object", "-w", step.Path)
			runCommand(t, root, "git", "update-index", "--add", "--cacheinfo", "120000,"+object+","+step.Path)
		case "deny":
			if runtime.GOOS != "windows" {
				return false
			}
			runCommand(t, root, "icacls", target, "/deny", "*S-1-1-0:(RD)")
			t.Cleanup(func() { exec.Command("icacls", target, "/remove:d", "*S-1-1-0").Run() })
		default:
			t.Fatalf("unknown step %q", step.Op)
		}
	}
	return true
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
	ignoredFiles, ignoredSubtrees := setOf(options.IgnoredFiles), setOf(options.IgnoredSubtrees)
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
	if runtime.GOOS != "windows" {
		t.Skip("the expected listings were recorded on Windows")
	}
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
			root := t.TempDir()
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
