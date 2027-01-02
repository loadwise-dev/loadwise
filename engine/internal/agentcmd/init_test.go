package agentcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStarterConfigUsesNearestSchemaWithinRepository(t *testing.T) {
	const schema = "node_modules/loadwise/schema/loadwise.config.schema.json"
	parent := t.TempDir()
	repository := filepath.Join(parent, "repo")
	project := filepath.Join(repository, "packages", "web")
	writeFile(t, filepath.Join(parent, schema), "{}")
	writeFile(t, filepath.Join(repository, ".git"), "gitdir: ../worktree")
	writeFile(t, filepath.Join(project, "package.json"), "{}")
	t.Chdir(project)

	checkPreview := func(want string) {
		t.Helper()
		var stdout, stderr strings.Builder
		if code := RunInit([]string{"--print-config"}, Installation{}, &stdout, &stderr); code != 0 {
			t.Fatalf("preview exited %d: %s", code, stderr.String())
		}
		var config map[string]any
		if err := json.Unmarshal([]byte(stdout.String()), &config); err != nil {
			t.Fatal(err)
		}
		if got := config["$schema"]; got != want {
			t.Errorf("schema = %q, want %q", got, want)
		}
	}
	checkPreview(publishedSchema)
	if err := os.MkdirAll(filepath.Join(project, schema), 0o755); err != nil {
		t.Fatal(err)
	}
	checkPreview(publishedSchema)
	writeFile(t, filepath.Join(repository, schema), "{}")
	checkPreview("../../" + schema)
	if err := os.Remove(filepath.Join(project, schema)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(project, schema), "{}")
	checkPreview("./" + schema)
}

func TestInit(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_STATE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, home)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for _, check := range []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{[]string{"--help"}, 0, initUsage, ""},
		{[]string{"extra"}, 2, "", initUsage},
		{[]string{"--mode", "no"}, 2, "", "--mode must be ask or auto."},
		{[]string{"--mcp", "on", "--no-mcp"}, 2, "", "Choose either --mcp or --no-mcp."},
		{[]string{"--tools", "claude"}, 2, "", "--tools accepts"},
		{[]string{"--print-config", "--global"}, 2, "", "Choose one starter configuration option on its own."},
		{[]string{"--print-config"}, 0, publishedSchema, ""},
		{[]string{"--write-config"}, 0, "Wrote ", ""},
		{[]string{"--write-config"}, 2, "", "loadwise.config.json already exists."},
		{[]string{"--no-edit-hooks", "--no-mcp"}, 0, "Local review history for future applied fixes: ", ""},
		{[]string{"--no-edit-hooks", "--no-mcp"}, 0, "AGENTS.md and CLAUDE.md are already up to date.", ""},
	} {
		var stdout, stderr strings.Builder
		code := RunInit(check.args, Installation{}, &stdout, &stderr)
		if code != check.code || !strings.Contains(stdout.String(), check.stdout) || !strings.Contains(stderr.String(), check.stderr) {
			t.Errorf("%q: %d %q %q", check.args, code, stdout.String(), stderr.String())
		}
	}
	if got := withDefaultHookMode([]string{"--hook", "--mode", "auto", "--hook"}); !slices.Equal(got, []string{"--hook", "warn", "--mode", "auto", "--hook", "warn"}) {
		t.Errorf("%q", got)
	}
}
