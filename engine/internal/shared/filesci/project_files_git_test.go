package filesci

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// A repository with the given files added to the index.
func repository(t *testing.T, files map[string]string) (string, func(args ...string) string) {
	t.Helper()
	root := filepath.ToSlash(t.TempDir())
	for name, text := range files {
		absolute := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(absolute, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		command := exec.Command("git", append([]string{"-C", root}, args...)...)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-q")
	git("add", "-f", ".")
	t.Cleanup(scanservice.EnableGit())
	return root, git
}

func listedBelow(root string, isIgnored func(string, bool) bool) []string {
	return relativeSorted(root, ListProjectFiles(osvfs.FS(), root, isIgnored, false).Files)
}

// Cases of the TypeScript files-scope tests.
func TestTrackedBuildNamedSourceFolderIsListedButRootBuildOutputIsNot(t *testing.T) {
	root, _ := repository(t, map[string]string{"src/build/settings.yaml": "a: 1\n", "dist/settings.yaml": "a: 1\n"})
	if files := listedBelow(root, nil); !slices.Contains(files, "src/build/settings.yaml") || slices.Contains(files, "dist/settings.yaml") {
		t.Errorf("files %v", files)
	}
}

func TestFileRecordedAsSymbolicLinkIsLeftOut(t *testing.T) {
	root, git := repository(t, map[string]string{"settings.yaml": "name: app\n", "static/mocha.js": "../node_modules/mocha.js"})
	blob := git("hash-object", "-w", "--", "static/mocha.js")
	git("rm", "-q", "--cached", "--", "static/mocha.js")
	git("update-index", "--add", "--cacheinfo", "120000,"+blob+",static/mocha.js")
	if files := listedBelow(root, nil); !slices.Equal(files, []string{"settings.yaml"}) {
		t.Errorf("files %v", files)
	}
}

func TestCoalescingIgnoredFilesStopsAtTheRootWithATrailingSeparator(t *testing.T) {
	root, _ := repository(t, map[string]string{"nested/entry.ts": "export {};"})
	result := ListProjectFiles(osvfs.FS(), root+"/", func(name string, _ bool) bool {
		if name != root && !strings.HasPrefix(name, root+"/") {
			t.Errorf("asked about %s above the root", name)
		}
		return true
	}, false)
	if !result.Tracked || len(result.Files) != 0 {
		t.Errorf("tracked %v, files %v", result.Tracked, result.Files)
	}
}

func TestIgnoredFolderIsLeftOutOfTheGitTextSearch(t *testing.T) {
	const marker = "needle-marker"
	root, _ := repository(t, map[string]string{"generated[old]/notes.txt": marker, "app.txt": marker})
	ignored := root + "/generated[old]"
	result := ListProjectFiles(osvfs.FS(), root, func(name string, _ bool) bool {
		return name == ignored || strings.HasPrefix(name, ignored+"/")
	}, false)
	found := SearchTrackedText(root, marker, result.Exclusions.Values())
	if found == nil || !slices.Equal(found.Values(), []string{root + "/app.txt"}) {
		t.Errorf("found %v", found)
	}
}
