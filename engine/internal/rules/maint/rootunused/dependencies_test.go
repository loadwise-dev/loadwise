package rootunused

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.ToSlash(root)
}

const dependencyManifest = "{\n  \"name\": \"demo\",\n  \"private\": true,\n  \"dependencies\": {\n    \"used-dep\": \"1.0.0\",\n    \"dead-dep\": \"1.0.0\",\n    \"cli-dep\": \"1.0.0\",\n    \"chained-dep\": \"1.0.0\",\n    \"needed-dep\": \"1.0.0\"\n  }\n}\n"

func dependencyTree(extra map[string]string) map[string]string {
	files := map[string]string{
		"package.json":                          dependencyManifest,
		"node_modules/used-dep/package.json":    `{"name":"used-dep"}`,
		"node_modules/dead-dep/package.json":    `{"name":"dead-dep"}`,
		"node_modules/cli-dep/package.json":     `{"name":"cli-dep","bin":"x.js"}`,
		"node_modules/chained-dep/package.json": `{"name":"chained-dep","dependencies":{"needed-dep":"1"}}`,
		"node_modules/needed-dep/package.json":  `{"name":"needed-dep"}`,
		"src/main.ts":                           "import { used } from 'used-dep';\nconsole.log(used);\n",
	}
	for name, content := range extra {
		files[name] = content
	}
	return files
}

// The expected finding was produced by dist/bin/loadwise.js maint on the same tree.
func TestCheckUnusedDependenciesReportsOnlyUnreferencedInstalledPackages(t *testing.T) {
	root := writeTree(t, dependencyTree(nil))
	findings := CheckUnusedDependencies(osvfs.FS(), root, PackageInventory{Inventory: []string{"package.json", "src/main.ts"}})
	if len(findings) != 2 {
		t.Fatalf("got %d findings, want dead-dep and chained-dep", len(findings))
	}
	// needed-dep stays out of the list because the installed chained-dep manifest names it.
	encoded, err := json.Marshal(findings[0])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"ruleId":"unused-dependency","file":"package.json","line":6,"column":5,"message":"No references to the installed runtime dependency \"dead-dep\" were found in this project.","suggestion":"Check deployment, plug-in and integration usage before removing the dependency."}`
	if string(encoded) != want {
		t.Fatalf("finding = %s\nwant      %s", encoded, want)
	}
}

func TestCheckUnusedDependenciesStopsOnUntrackedLoaders(t *testing.T) {
	root := writeTree(t, dependencyTree(map[string]string{"src/load.js": "require('plugins/' + name);\n"}))
	findings := CheckUnusedDependencies(osvfs.FS(), root, PackageInventory{Inventory: []string{"package.json", "src/main.ts", "src/load.js"}})
	if len(findings) != 0 {
		t.Fatalf("a computed require leaves the evidence incomplete, got %d findings", len(findings))
	}
}

func TestCheckUnusedDependenciesCountsTextReferencesAndBinaries(t *testing.T) {
	root := writeTree(t, dependencyTree(map[string]string{
		"config.yml":  "plugins:\n  - dead-dep/plugin\n  - chained-dep\n",
		"image.bin":   "\x00\x01\x02",
		"src/page.js": "const jsx = 1;\n",
	}))
	findings := CheckUnusedDependencies(osvfs.FS(), root, PackageInventory{Inventory: []string{"package.json", "src/main.ts", "config.yml", "image.bin", "src/page.js"}})
	// image.bin holds NUL bytes without a UTF-16 byte order mark, so the evidence is binary and skipped.
	if len(findings) != 0 {
		t.Fatalf("got %d findings, want none", len(findings))
	}
}
