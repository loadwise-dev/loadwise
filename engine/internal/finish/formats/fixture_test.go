package formats

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
)

// TestFixtureMatchesJavaScript writes testdata/fixture.json's small repository to a temporary directory and renders its
// entries in every format: verified and rejected SARIF fixes (byte order marks, CRLF, surrogate pairs, conflicts,
// review-only fixes, files outside the project or in .git), fallback files, a package scan and coverage notes. The
// expected outputs come from the reference JavaScript, with <ROOT> for the directory and <PARENT> for its parent and
// <version> for the version of the build.
func TestFixtureMatchesJavaScript(t *testing.T) {
	raw, err := os.ReadFile("testdata/fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsv.Parse(string(winrecording.Version(raw)))
	if err != nil {
		t.Fatal(err)
	}
	fixture := value.(*jsv.Object)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range fixture.Object("files").Members() {
		target := filepath.Join(directory, filepath.FromSlash(file.Key))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(file.Value.(string)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	place := func(text string) string {
		return filepath.FromSlash(strings.Replace(text, "<ROOT>", filepath.ToSlash(directory), 1))
	}
	items, _ := fixture.Array("entries")
	entries := make([]Entry, len(items))
	for index, item := range items {
		fields := item.(*jsv.Object)
		entries[index] = Entry{Pillar: fields.Str("pillar"), Root: place(fields.Str("root"))}
		if repositoryDirectory, ok := fields.String("repositoryDirectory"); ok {
			entries[index].RepositoryDirectory = place(repositoryDirectory)
		}
		entries[index].Report, _ = fields.Get("report").(*jsv.Object)
		entries[index].Coverage, _ = fields.Get("coverage").(*jsv.Object)
	}
	quoted := jsv.Quote(directory)
	for _, output := range fixture.Object("outputs").Members() {
		got, err := Render(output.Key, entries, testHost(directory))
		if err != nil {
			t.Errorf("%s: %v", output.Key, err)
			continue
		}
		slashDir := filepath.ToSlash(directory)
		got = strings.ReplaceAll(got, "vscode://file/"+strings.TrimPrefix(slashDir, "/"), "vscode://file/<ROOT>")
		got = strings.ReplaceAll(strings.ReplaceAll(got, directory, "<ROOT>"), quoted[1:len(quoted)-1], "<ROOT>")
		got = strings.ReplaceAll(got, slashDir, "<ROOT>")
		got = strings.ReplaceAll(got, filepath.Dir(directory), "<PARENT>")
		if want := winrecording.Paths(output.Value.(string), `\`); got != want {
			t.Errorf("%s: %s", output.Key, firstDifference(got, want))
		}
	}
}
