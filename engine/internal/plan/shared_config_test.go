package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func performanceConfigPlan(t *testing.T, files map[string]string, engine Engine, args ...string) Child {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	command := append([]string{"check", "--only", "perf"}, args...)
	result, err := (Options{Engine: engine}).Build(root, command, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Children) != 1 {
		t.Fatalf("unexpected child count %d", len(result.Children))
	}
	return result.Children[0]
}

func TestPerformanceSharedEmptyWorkspaceConfig(t *testing.T) {
	files := map[string]string{"tsconfig.json": `{"files":[],"compilerOptions":{"strict":true}}`}
	child := performanceConfigPlan(t, files, nil)
	if child.Err == nil || child.Err.ExitCode != 2 || !strings.Contains(child.Err.Message, "'files' list") {
		t.Fatalf("expected config error, got %v", child.Err)
	}
	files["package.json"] = `{"workspaces":["packages/*"]}`
	for _, pkg := range []string{"alpha", "beta"} {
		base := "packages/" + pkg + "/"
		files[base+"package.json"] = `{"name":"` + pkg + `"}`
		files[base+"tsconfig.json"] = `{"extends":"../../tsconfig.json","include":["src"]}`
		files[base+"src/"+pkg+".ts"] = "export const value = 1"
	}
	child = performanceConfigPlan(t, files, nil)
	if child.Err != nil || len(child.Requests) != 1 {
		t.Fatalf("expected both packages, got %v and %d requests", child.Err, len(child.Requests))
	}
	for _, file := range []string{"alpha.ts", "beta.ts"} {
		if !strings.Contains(string(child.Requests[0]), file) {
			t.Errorf("workspace request missing %q", file)
		}
	}
}
