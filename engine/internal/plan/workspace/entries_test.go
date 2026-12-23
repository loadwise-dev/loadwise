package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeferredProgramsKeepPackagesWithoutExpandingRoots(t *testing.T) {
	root := monorepo(t, map[string]string{
		"package.json":              `{"workspaces":["packages/*"]}`,
		"packages/ui/package.json":  `{"name":"ui"}`,
		"packages/ui/tsconfig.json": `{"compilerOptions":{"allowJs":true},"include":["src/**/*"]}`,
		"packages/ui/src/main.ts":   "export const main = true",
		"packages/ui/src/app.vue":   "<script>export default {}</script>",
		"other.ts":                  "export const other = 1",
	})
	config := filepath.Join(root, "packages", "ui", "tsconfig.json")
	entries := []ScanEntry{{Config: config}}
	standalone := []string{filepath.Join(root, "other.ts")}
	preview := newPlanner(root, Options{}).planPrograms(entries, standalone)
	deferred := newPlanner(root, Options{DeferPrograms: true})
	packages := deferred.planPrograms(entries, standalone)
	if len(preview) != 2 || len(packages) != 1 || packages[0].Config != config ||
		len(packages[0].WorkspacePackages) != 1 || packages[0].WorkspacePackages[0] != preview[0].WorkspacePackages[0] {
		t.Fatalf("programs = %+v, package mappings = %+v", preview, packages)
	}
	if len(deferred.configs.projects[config].fileNames) != 0 {
		t.Fatal("discovery expanded the roots before the source planner")
	}
}

func TestDeferredProgramsKeepReferenceErrors(t *testing.T) {
	for _, source := range []string{`{"references":[{"path":"missing"}]}`, `{"refere\u006eces":[{"path":"missing"}]}`} {
		root := monorepo(t, map[string]string{"tsconfig.json": source})
		discover := func(deferred bool) error {
			planner := newPlanner(root, Options{DeferPrograms: deferred})
			return run(func() { planner.planPrograms(planner.projectConfigs("tsconfig.json"), nil) })
		}
		ordinary, deferred := discover(false), discover(true)
		if ordinary == nil || deferred == nil || ordinary.Error() != deferred.Error() {
			t.Fatalf("reference errors = %v, %v", ordinary, deferred)
		}
	}
}

func TestFolderInputOfTheRootConfigLeavesOutOtherPackages(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "tsconfig.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	planner := newPlanner(root, Options{})
	ownership := &Ownership{
		RootConfig:     fileKey(filepath.Join(root, "tsconfig.json")),
		RootExclusions: map[string]bool{"packages/web": true},
	}
	entries := planner.workspaceEntries([]string{"."}, ownership)
	if len(entries) != 1 || !entries[0].ExcludedRoots["packages/web"] {
		t.Fatalf("entries = %+v", entries)
	}
}
