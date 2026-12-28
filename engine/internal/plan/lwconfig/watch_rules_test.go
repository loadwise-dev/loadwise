package lwconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWatchAndEditorSkipHiddenRules(t *testing.T) {
	root := t.TempDir()
	env := map[string]string{}
	getenv := func(key string) string { return env[key] }
	skipped := func(args ...string) []string {
		t.Helper()
		options, err := ParseCheckArgs(args, root, getenv)
		if err != nil {
			t.Fatal(err)
		}
		return SkipRules(options.Settings, options, getenv)
	}
	ordinary := skipped("--json")
	if len(ordinary) == 0 {
		t.Fatal("default check should prune hidden rules")
	}
	for _, format := range []string{"text", "json", "editor"} {
		if got := skipped("--watch", "--format", format); !slices.Equal(ordinary, got) {
			t.Errorf("watch %s skipped %d, want %d", format, len(got), len(ordinary))
		}
	}
	env[editorScanVariable] = "1"
	if got := skipped("--json"); !slices.Equal(ordinary, got) {
		t.Errorf("editor skipped %d, want %d", len(got), len(ordinary))
	}
	if got := skipped("--json", "--include-contextual"); len(got) > 0 {
		t.Errorf("contextual editor skipped %d", len(got))
	}
	env[runHiddenRulesVariable] = "1"
	if got := skipped("--format", "editor"); len(got) > 0 {
		t.Errorf("forced full scan skipped %d", len(got))
	}
	delete(env, runHiddenRulesVariable)
	config := filepath.Join(root, "loadwise.config.json")
	explicit := fmt.Sprintf(`{"rules":{%q:"warn"}}`, ordinary[0])
	if err := os.WriteFile(config, []byte(explicit), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := skipped("--watch", "--json"); slices.Contains(got, ordinary[0]) {
		t.Error("watch still skipped the explicitly requested rule")
	}
	if err := os.WriteFile(config, []byte(`{"showUnprovenRules":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := skipped("--watch", "--json"); len(got) > 0 {
		t.Errorf("after enabling hidden rules skipped %d", len(got))
	}
}
