package syntaxops

import (
	"os"
	"path/filepath"
	"testing"
)

// A missing base leaves the listed files readable, and a config that does not exist lists none.
func TestTsconfigWithMissingBaseAndMissingConfig(t *testing.T) {
	project := t.TempDir()
	config := filepath.Join(project, "tsconfig.json")
	if err := os.WriteFile(config, []byte(`{"extends":"./none.json","files":["a.ts"],"references":[{"path":"./b"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(name string) tsconfigResult {
		t.Helper()
		result, err := tsconfig(tsconfigInput{Config: name})
		if err != nil {
			t.Fatal(err)
		}
		return result.(tsconfigResult)
	}
	if got := read(config); len(got.Files) != 1 || !got.HasReferences {
		t.Errorf("unexpected reading %+v", got)
	}
	if got := read(filepath.Join(project, "absent.json")); got.Files != nil {
		t.Errorf("a missing config listed %v", got.Files)
	}
}
