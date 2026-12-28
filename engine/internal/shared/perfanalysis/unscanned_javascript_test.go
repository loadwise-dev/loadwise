package perfanalysis

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func TestExcludedByFollowsOnlyTheAuthorsExclude(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"tsconfig.json":      `{"include":["src/**/*.ts"],"exclude":["old"]}`,
		"src/report.js":      "",
		"src/report.jsx":     "",
		"src/worker.cjs":     "",
		"old/report.js":      "",
		"old/report-old.jsx": "",
	}
	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	isExcluded := ExcludedBy(bundled.WrapFS(osvfs.FS()), filepath.Join(root, "tsconfig.json"))
	for name, want := range map[string]bool{
		"src/report.js": false,
		// TypeScript lists report.js alone when both exist.
		"src/report.jsx":     false,
		"src/worker.cjs":     false,
		"old/report.js":      true,
		"old/report-old.jsx": true,
	} {
		if got := isExcluded(filepath.ToSlash(filepath.Join(root, filepath.FromSlash(name)))); got != want {
			t.Errorf("%s excluded: %v, want %v", name, got, want)
		}
	}
}
