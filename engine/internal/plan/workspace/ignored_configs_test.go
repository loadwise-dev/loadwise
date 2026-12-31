package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	planfiles "github.com/loadwise-dev/loadwise/engine/internal/plan/files"
)

func TestIgnoredPackageConfigsAreNotedOnce(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"package.json":                     `{"workspaces":["packages/*"]}`,
		"loadwise.config.json":             `{}`,
		"packages/a/package.json":          `{"name":"a"}`,
		"packages/a/tsconfig.json":         `{}`,
		"packages/a/index.ts":              "export const a = 1;",
		"packages/a/loadwise.config.json":  `{}`,
		"packages/b/package.json":          `{"name":"b"}`,
		"packages/b/tsconfig.json":         `{}`,
		"packages/b/index.ts":              "export const b = 1;",
		"packages/b/loadwise.config.jsonc": `{}`,
	} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	notesFor := func(config string) []string {
		p := newPlanner(root, Options{Project: ".", Directories: planfiles.NewWorkingTree().Directories(),
			Flags: CheckFlags{LoadwiseConfig: config}})
		notes := []string{}
		p.notes = &notes
		p.noteIgnoredPackageConfigs(root)
		return slices.DeleteFunc(notes, func(note string) bool { return !strings.Contains(note, "package configs") })
	}
	notes := notesFor("")
	if len(notes) != 1 || !strings.Contains(notes[0], "packages/a/loadwise.config.json, packages/b/loadwise.config.jsonc.") {
		t.Errorf("notes = %q", notes)
	}
	inUse := notesFor(filepath.Join(root, "packages", "a", "loadwise.config.json"))
	if len(inUse) != 1 || strings.Contains(inUse[0], "packages/a/") {
		t.Errorf("notes with a package config in use = %q", inUse)
	}
	if err := os.WriteFile(filepath.Join(root, "loadwise.config.json"), []byte(`{"extends":"./packages/b/loadwise.config.jsonc"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	extended := notesFor("")
	if len(extended) != 1 || !strings.Contains(extended[0], "packages/a/") || strings.Contains(extended[0], "packages/b/") {
		t.Errorf("notes with an extended package config = %q", extended)
	}
}
