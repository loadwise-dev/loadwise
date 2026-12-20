package sharedcore

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDeclaredWorkspaceDirectories(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/package.json":                     `{"name":"root","workspaces":["apps/*","libs/**","!libs/skip"]}`,
		"/repo/apps/web/package.json":            `{"name":"@org/web"}`,
		"/repo/apps/web/tsconfig.json":           `{}`,
		"/repo/apps/api/package.json":            `{"name":"api"}`,
		"/repo/apps/none/readme.md":              "",
		"/repo/libs/a/package.json":              `{}`,
		"/repo/libs/deep/b/package.json":         `{}`,
		"/repo/libs/skip/package.json":           `{}`,
		"/repo/libs/node_modules/x/package.json": `{}`,
	}, true)
	got := DeclaredWorkspaceDirectories(fileSystem, "/repo", declaredPath)
	want := []string{"/repo/apps/api", "/repo/apps/web", "/repo/libs/a", "/repo/libs/deep/b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	listed := discoverResolvedWorkspaces(fileSystem, "/repo", declaredPath, nil)
	if len(listed.Packages) != 1 || listed.Packages[0].Name != "@org/web" || listed.Packages[0].Config != "/repo/apps/web/tsconfig.json" {
		t.Fatalf("packages %+v", listed.Packages)
	}
	names := []string{}
	for _, workspace := range listed.WithoutConfig {
		names = append(names, workspace.Name)
	}
	if !reflect.DeepEqual(names, []string{"api", "libs/a", "libs/deep/b"}) {
		t.Fatalf("without config %v", names)
	}
}

func TestPnpmWorkspaceAndMembership(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/pnpm-workspace.yaml": "packages:\n  - 'pkgs/*'\n",
		"/repo/pkgs/a/package.json": `{}`,
		"/repo/pkgs/b/package.json": `{}`,
	}, true)
	if !hasWorkspaceDeclaration(fileSystem, "/repo") {
		t.Fatal("pnpm declaration")
	}
	if got := workspacePatterns(fileSystem, "/repo", declaredPath); !reflect.DeepEqual(got, []string{"pkgs/*"}) {
		t.Fatalf("patterns %v", got)
	}
}

func TestWorkspaceSourceEntry(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/pkg/package.json":     `{"types":"./dist/index.d.ts","main":"dist/index.js"}`,
		"/pkg/src/index.ts":     "",
		"/pkg/src/util/x.tsx":   "",
		"/pkg/src/sub/index.ts": "",
	}, true)
	if got, ok := WorkspaceSourceEntry(fileSystem, "/pkg", ""); !ok || got != "/pkg/src/index.ts" {
		t.Errorf("entry %q %v", got, ok)
	}
	if got, ok := WorkspaceSourceEntry(fileSystem, "/pkg", "util/x"); !ok || got != "/pkg/src/util/x.tsx" {
		t.Errorf("subpath %q %v", got, ok)
	}
	if got, ok := WorkspaceSourceEntry(fileSystem, "/pkg", "sub"); !ok || got != "/pkg/src/sub/index.ts" {
		t.Errorf("folder index %q %v", got, ok)
	}
	if _, ok := WorkspaceSourceEntry(fileSystem, "/pkg", "../escape"); ok {
		t.Error("escape must not resolve")
	}
}

func TestGeneratedConfigHint(t *testing.T) {
	if !IsGeneratedConfigPath("./.nuxt/tsconfig.json") || IsGeneratedConfigPath("./tsconfig.json") {
		t.Error("IsGeneratedConfigPath")
	}
	if GeneratedConfigHint("x/.svelte-kit/tsconfig.json", true) != "Run `svelte-kit sync` for full coverage." || GeneratedConfigHint("", false) != "" {
		t.Error("GeneratedConfigHint")
	}
}
