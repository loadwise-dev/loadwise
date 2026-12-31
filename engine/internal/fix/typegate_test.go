package fix

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// gateTrial asks the type gate of the run about one candidate text of a file on disk.
func gateTrial(t *testing.T, r *run, name, candidate string) string {
	t.Helper()
	file := filepath.Join(r.directory, filepath.FromSlash(name))
	contents, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	original := string(contents)
	originals, candidates := jskit.NewMap[string, *string](), jskit.NewMap[string, string]()
	originals.Set(file, &original)
	candidates.Set(file, candidate)
	found, err := r.newTypeErrors(originals, candidates)
	if err != nil {
		t.Fatal(err)
	}
	reason, _ := found.Get(file)
	return reason
}

func newTestRun(t *testing.T, root string) *run {
	t.Helper()
	r, err := newRun(root)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The files on disk do not change during a run, so its trials read each once. The next run reads them again.
func TestTypeGateReadsTheProjectOncePerRun(t *testing.T) {
	const imported = "import { unchanged } from './b';\nexport const a"
	solution := map[string]string{"tsconfig.app.json": `{"compilerOptions":{"types":[],"noLib":true},"include":["src"]}`, "src/a.ts": "export const a = 1;\n"}
	for name, sample := range map[string]struct {
		files map[string]string
		// solution makes the root config only name tsconfig.app.json.
		solution                bool
		file, candidate         string
		changed, contents       string
		beforeError, afterError bool
	}{
		"an unchanged file": {files: map[string]string{"a.ts": imported + " = unchanged;\n", "b.ts": "export const unchanged = 1;\n"},
			file: "a.ts", candidate: imported + ": number = unchanged;\n", changed: "b.ts", contents: "export const unchanged = 'text';\n", afterError: true},
		"the configs of a solution": {files: solution, solution: true,
			file: "src/a.ts", candidate: "export const a: string = 1;\n", changed: "tsconfig.app.json", contents: `{"include":["other"]}`, beforeError: true},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, sample.files)
			if sample.solution {
				put(t, `{"files":[],"references":[{"path":"./tsconfig.app.json"}]}`, root, "tsconfig.json")
			}
			first := newTestRun(t, root)
			if reason := gateTrial(t, first, sample.file, sample.candidate); (reason != "") != sample.beforeError {
				t.Fatalf("before the change: %q", reason)
			}
			put(t, sample.contents, root, filepath.FromSlash(sample.changed))
			if reason := gateTrial(t, first, sample.file, sample.candidate); (reason != "") != sample.beforeError {
				t.Errorf("the same run read %s again: %q", sample.changed, reason)
			}
			if reason := gateTrial(t, newTestRun(t, root), sample.file, sample.candidate); (reason != "") != sample.afterError {
				t.Errorf("a new run did not read %s: %q", sample.changed, reason)
			}
		})
	}
}

func TestTypeGateSaysWhenItCannotCheckEveryImporter(t *testing.T) {
	// One more importer than the gate checks for a file that lost an export.
	const tooManyImporters = 201
	for importers, reported := range map[int]bool{1: false, tooManyImporters: true} {
		files := map[string]string{"reader.ts": "export const value = 1;\nexport const other = 2;\n"}
		for index := range importers {
			files[fmt.Sprintf("route%d.ts", index)] = "import { value } from './reader';\nexport const result: number = value;\n"
		}
		r := newTestRun(t, project(t, files))
		if reason := gateTrial(t, r, "reader.ts", "export const other = 2;\n"); !strings.Contains(reason, "TS2305") {
			t.Errorf("%d importers: %q", importers, reason)
		}
		note := r.unchecked[filepath.Join(r.directory, "reader.ts")]
		if strings.HasPrefix(note, "not every file importing ") != reported {
			t.Errorf("%d importers: note %q", importers, note)
		}
	}
}
