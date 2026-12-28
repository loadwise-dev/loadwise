package plan

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

func TestCheckWorkspacePreflight(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "packages", "web"), 0755); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{
		"package.json":              `{"workspaces":["packages/*"]}`,
		"packages/web/package.json": `{"name":"@project/web"}`,
	} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	admitted := errors.New("admitted")
	options := Options{Admit: func(*lwconfig.CheckOptions) error { return admitted }}
	for _, selector := range []string{"missing", "", "  ", "web", "@project/web", "packages/web"} {
		_, err := options.Build(root, []string{"check", "--workspace", "web", "--workspace", selector}, func(string) string { return "" })
		if selector == "web" || selector == "@project/web" || selector == "packages/web" {
			if !errors.Is(err, admitted) {
				t.Errorf("valid selector %q: %v", selector, err)
			}
			continue
		}
		want := "--workspace needs a name"
		if selector == "missing" {
			want = "--workspace missing matches no workspace package"
		}
		var invalid *Error
		if !errors.As(err, &invalid) || invalid.ExitCode != 2 || !strings.HasPrefix(invalid.Stderr(), want) || strings.Count(invalid.Stderr(), "\n") != 1 {
			t.Errorf("selector %q should fail once before admission, got %v", selector, err)
		}
	}
}
