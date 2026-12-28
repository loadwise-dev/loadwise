package engine

import (
	"slices"
	"testing"
)

func TestStandaloneReplayChecksOnlyUnplannedImplementationFiles(t *testing.T) {
	golden := &fixtureGolden{
		Root:   "/app",
		Config: fixtureConfig{Analyzers: []string{standalonePillar}},
		Files: map[string]string{
			"src/service.ts":    "",
			"src/types.d.ts":    "",
			"tools/release.mjs": "",
			"package.json":      "",
			"src/bundle.min.js": "",
		},
	}
	layout := newFixtureLayout(golden)
	planned := map[string]bool{"/app/src/service.ts": true}
	if paths := fixtureStandalonePaths(golden, layout, planned); !slices.Equal(paths, []string{"/app/tools/release.mjs"}) {
		t.Fatalf("standalone paths = %v", paths)
	}
	golden.Config.Files = []string{"src/service.ts"}
	if paths := fixtureStandalonePaths(golden, layout, map[string]bool{}); len(paths) != 0 {
		t.Fatalf("filtered replay checked unrelated paths %v", paths)
	}
	golden.Config = fixtureConfig{Analyzers: []string{"performance"}}
	if paths := fixtureStandalonePaths(golden, layout, map[string]bool{}); len(paths) != 0 {
		t.Fatalf("performance replay ran reliability checks on %v", paths)
	}
}

func TestFixtureMarkersRespectCheckoutBoundaries(t *testing.T) {
	for _, test := range []struct {
		root       string
		disk       map[string]string
		wantMarker bool
	}{
		{"C:/checkout/src", nil, true},
		{"C:/checkout-other/e2e", nil, false},
		{"C:/other/service", map[string]string{"package.json": "{}"}, true},
	} {
		golden := &fixtureGolden{Root: test.root, Cwd: "C:/checkout", DiskFiles: test.disk}
		layout := newFixtureLayout(golden)
		files, err := fixtureFiles(golden, layout, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, present := files[layout.absolute("package.json")]; present != test.wantMarker {
			t.Errorf("marker at %s = %v, want %v", test.root, present, test.wantMarker)
		}
	}
}

func TestBareDeviceSourceRestoresOriginalPath(t *testing.T) {
	const target = `\\.\nul\vfs\1\project\source.tsx`
	golden := &fixtureGolden{Target: target, Files: map[string]string{target: "export {}"}}
	layout := newFixtureLayout(golden)
	files, err := fixtureFiles(golden, layout, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := layout.absolute(target)
	if path != "/vfs/1/project/source.tsx" || files[path] != golden.Files[target] {
		t.Fatalf("device source mapped to %q with text %q", path, files[path])
	}
	if got := layout.restore(jsonEscaped(path)); got != jsonEscaped(target) {
		t.Errorf("restored source = %q, want %q", got, jsonEscaped(target))
	}
}
