package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
)

type fixture struct {
	Files      map[string]string `json:"files"`
	Base       string            `json:"base"`
	Project    string            `json:"project"`
	Workspaces []string          `json:"workspaces"`
}

// expectedRun is testdata/expected/<fixture>.json, written by the reference CLI with the fixture folder as <root>.
type expectedRun struct {
	Children []string       `json:"children"`
	Markup   *MarkupPayload `json:"markup"`
	Programs []string       `json:"programs"`
}

func writeFixture(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		filename := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// withRootPlaceholder writes root as <root> in every spelling the plan uses: native, forward slashes and
// JSON-escaped inside the encoded workspace packages.
func withRootPlaceholder(t *testing.T, run expectedRun, root string) expectedRun {
	t.Helper()
	encoded, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	escaped, _ := json.Marshal(root)
	once := string(escaped[1 : len(escaped)-1])
	twice, _ := json.Marshal(once)
	text := strings.NewReplacer(
		string(twice[1:len(twice)-1]), "<root>",
		once, "<root>",
		filepath.ToSlash(root), "<root>",
	).Replace(string(encoded))
	var normalized expectedRun
	if err := json.Unmarshal([]byte(text), &normalized); err != nil {
		t.Fatal(err)
	}
	return normalized
}

// TestFixtures compares the plan of small workspaces with what the reference CLI sent the engine for them.
func TestFixtures(t *testing.T) {
	var fixtures map[string]fixture
	readJSONFile(t, filepath.Join("testdata", "fixtures.json"), &fixtures)
	for name, spec := range fixtures {
		t.Run(name, func(t *testing.T) {
			var want expectedRun
			readJSONFile(t, filepath.Join("testdata", "expected", name+".json"), &want)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			files := spec.Files
			if spec.Base != "" {
				files = fixtures[spec.Base].Files
			}
			writeFixture(t, root, files)
			target, err := Discover(root, Options{
				Project:    spec.Project,
				Workspaces: spec.Workspaces,
				Lister:     newSystemLister(root),
				Flags:      CheckFlags{SkipHiddenRules: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			planned := plannedRun(target)
			for index, program := range want.Programs {
				// A program names its folder as a path and again inside the JSON of its workspace packages.
				want.Programs[index] = winrecording.Paths(winrecording.Paths(program, `\\`), `\`)
			}
			got := withRootPlaceholder(t, expectedRun{planned.children, planned.markup, planned.programs}, root)
			if !reflect.DeepEqual(want.Children, got.Children) {
				t.Errorf("%s", describeDifference("child argv", want.Children, got.Children))
			}
			if !reflect.DeepEqual(want.Markup, got.Markup) {
				wantJSON, _ := json.Marshal(want.Markup)
				gotJSON, _ := json.Marshal(got.Markup)
				t.Errorf("markup differs\n  want %s\n  got  %s", wantJSON, gotJSON)
			}
			if !reflect.DeepEqual(want.Programs, got.Programs) {
				t.Errorf("%s", describeDifference("program configs", want.Programs, got.Programs))
			}
		})
	}
}
