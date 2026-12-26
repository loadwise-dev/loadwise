package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestBoundaryFollowsWhatTheSystemResolves(t *testing.T) {
	root := t.TempDir()
	junction := filepath.Join(root, "packages", "linked")
	if err := os.MkdirAll(junction, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	resolve := nativeRealpath
	defer func() { nativeRealpath = resolve }()
	// A junction cannot be made here; filepath.EvalSymlinks would return it unchanged.
	nativeRealpath = func(path string) (string, error) {
		if path == junction {
			return outside, nil
		}
		return resolve(path)
	}
	if newPlanner(root, Options{}).workspaceBoundary(root)(junction) {
		t.Fatal("a folder that resolves outside the project is inside its boundary")
	}
}

func TestFoldersHoldingAnswersAsAPassOverTheFiles(t *testing.T) {
	root := t.TempDir()
	files := []string{
		filepath.ToSlash(filepath.Join(root, "packages", "a", "src", "one.ts")),
		filepath.ToSlash(filepath.Join(root, "packages", "ab", "two.ts")),
	}
	holding := foldersHolding(files)
	for _, folder := range []string{"", "packages", "packages/a", "packages/a/src", "packages/ab", "packages/abc", "packages/b", "packages/a/src/one.ts"} {
		directory := filepath.Join(root, filepath.FromSlash(folder))
		want := insideOrEqual(directory, files[0]) || insideOrEqual(directory, files[1])
		if got := holding[fileKey(directory)]; got != want {
			t.Errorf("%q holds a source: %v, want %v", folder, got, want)
		}
	}
}

// A root config over 20,000 files in a monorepo whose last 100 packages it leaves out.
func BenchmarkLeavesOut(b *testing.B) {
	root := b.TempDir()
	var files []string
	for index := range 20_000 {
		files = append(files, filepath.ToSlash(filepath.Join(root, "packages", fmt.Sprint(index%100), fmt.Sprint(index)+".ts")))
	}
	packages := make([]string, 200)
	for index := range packages {
		packages[index] = filepath.Join(root, "packages", fmt.Sprint(index))
	}
	b.Run("pass over the sources", func(b *testing.B) {
		for b.Loop() {
			for _, directory := range packages {
				for _, file := range files {
					if insideOrEqual(directory, file) {
						break
					}
				}
			}
		}
	})
	b.Run("folders holding", func(b *testing.B) {
		for b.Loop() {
			holding := foldersHolding(files)
			for _, directory := range packages {
				_ = holding[fileKey(directory)]
			}
		}
	})
}

func TestPackagesAroundReadsEachMonorepoOnce(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string) {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"workspaces":["packages/*"]}`)
	write("packages/a/package.json", `{"name":"a"}`)
	write("packages/b/package.json", `{"name":"b"}`)
	lookup := PackagesAround(nil)
	first, err := lookup(filepath.Join(root, "packages", "a"))
	if err != nil || len(first) != 2 {
		t.Fatalf("packages = %v, %v", first, err)
	}
	// A second folder of the monorepo answers without reading the manifests again.
	write("packages/a/package.json", `{"name":"renamed"}`)
	second, err := lookup(filepath.Join(root, "packages", "b"))
	if err != nil || fmt.Sprint(second) != fmt.Sprint(first) {
		t.Fatalf("packages = %v, %v; want %v", second, err, first)
	}
}
