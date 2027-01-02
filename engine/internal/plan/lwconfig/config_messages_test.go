package lwconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestJSONCNoteUsesTheInvocationDirectory(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "sub project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ConfigFileName), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, JSONCConfigFileName), []byte(`{"checkers":["maint"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	options := LoadOptions{Directory: project, Cwd: root, ConfigFlag: "--config", Getenv: func(string) string { return "" }}
	settings, err := LoadWith(options)
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Notes) != 1 || !strings.HasSuffix(settings.Notes[0], "with --config 'sub project/loadwise.config.jsonc'.") {
		t.Fatalf("unexpected advice: %q", settings.Notes)
	}
	explicit := "sub project/loadwise.config.jsonc"
	options.Explicit = &explicit
	selected, err := LoadWith(options)
	if err != nil || !slices.Equal(selected.Checkers, []string{"maint"}) {
		t.Fatalf("suggested config did not load: %v", err)
	}
}

func TestCheckerDiagnosticsSkipNonStrings(t *testing.T) {
	root := t.TempDir()
	config := `{"checkers":[{"toString":null},"typo"]}`
	if err := os.WriteFile(filepath.Join(root, ConfigFileName), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(root, nil)
	const expected = "checkers must be an array of non-empty strings.\n  - unknown checker \"typo\""
	if err == nil || !strings.Contains(err.Error(), expected) {
		t.Fatalf("unexpected diagnostic: %v", err)
	}
}
