package frontendlifecycle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func projectFiles() map[string]string {
	return map[string]string{
		"/work/package.json":                `{"name":"root"}`,
		"/work/apps/dashboard/package.json": "\uFEFF" + `{"dependencies":{"next":"1","react":"2"},"devDependencies":{"zod":"3"},"peerDependencies":["a","b"],"optionalDependencies":null}`,
		"/work/apps/dashboard/app/page.tsx": "",
		"/work/apps/broken/package.json":    `{"dependencies":`,
		"/work/loose/file.ts":               "",
	}
}

func TestPackagePathIsRelativeToNearestPackage(t *testing.T) {
	fileSystem := vfstest.FromMap(projectFiles(), true)
	cases := map[string]string{
		"/work/apps/dashboard/app/page.tsx": "app/page.tsx",
		"/work/loose/file.ts":               "loose/file.ts",
		"/work/apps/dashboard/package.json": "package.json",
	}
	for fileName, want := range cases {
		if got := PackagePath(fileSystem, fileName); got != want {
			t.Errorf("PackagePath(%q) = %q, want %q", fileName, got, want)
		}
	}
}

type packageInventoryFS struct {
	vfs.FS
	scan *rule.Scan
}

func (files packageInventoryFS) LoadwiseScan() *rule.Scan { return files.scan }

func TestRelativeRouteUsesTheScanDirectory(t *testing.T) {
	files := packageInventoryFS{
		FS:   vfstest.FromMap(projectFiles(), true),
		scan: &rule.Scan{CurrentDirectory: "/work/apps/dashboard"},
	}
	if got := PackagePath(files, "app/page.tsx"); got != "app/page.tsx" {
		t.Errorf("relative page = %q", got)
	}
}

func TestNearestPackageRootStopsAtFilesystemRoot(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{"/lonely/file.ts": ""}, true)
	if root, found := NearestPackageRoot(fileSystem, "/lonely"); found {
		t.Errorf("NearestPackageRoot found %q, want none", root)
	}
}

func TestManifestDependenciesKeepsFieldOrderAndReadsArrays(t *testing.T) {
	fileSystem := vfstest.FromMap(projectFiles(), true)
	got := ManifestDependencies(fileSystem, "/work/apps/dashboard").Values()
	want := []string{"next", "react", "zod", "0", "1"}
	if len(got) != len(want) {
		t.Fatalf("ManifestDependencies = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("ManifestDependencies = %v, want %v", got, want)
		}
	}
	if broken := ManifestDependencies(fileSystem, "/work/apps/broken"); broken.Len() != 0 {
		t.Errorf("a manifest that does not parse declares nothing, got %v", broken.Values())
	}
	if missing := ManifestDependencies(fileSystem, "/work/loose"); missing.Len() != 0 {
		t.Errorf("a missing manifest declares nothing, got %v", missing.Values())
	}
}

func TestHasPrivateSegmentUnwrapsRouteGroups(t *testing.T) {
	cases := []struct {
		segments []string
		want     bool
	}{
		{[]string{"(dashboard)", "home"}, true},
		{[]string{"blog", "Admin"}, true},
		{[]string{"blog", "(marketing)"}, false},
		{[]string{"administrator"}, false},
		{nil, false},
	}
	for _, testCase := range cases {
		if got := HasPrivateSegment(testCase.segments); got != testCase.want {
			t.Errorf("HasPrivateSegment(%v) = %v, want %v", testCase.segments, got, testCase.want)
		}
	}
}
