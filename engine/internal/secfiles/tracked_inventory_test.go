package secfiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// redirectedFS resolves one directory somewhere else, as a parent swapped for a link would.
type redirectedFS struct {
	vfs.FS
	from, to string
}

func (fileSystem redirectedFS) Realpath(path string) string {
	if path == fileSystem.from {
		return fileSystem.to
	}
	return fileSystem.FS.Realpath(path)
}

func trackedProject(t *testing.T, files map[string]string) string {
	t.Helper()
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		writeProjectFile(t, filepath.ToSlash(folder)+"/"+name, text)
	}
	for _, arguments := range [][]string{{"init", "-q"}, {"-c", "core.longpaths=true", "add", "-A", "-f"}} {
		command := exec.Command("git", append([]string{"-C", folder}, arguments...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", arguments, err, output)
		}
	}
	t.Cleanup(scanservice.EnableGit())
	return filepath.ToSlash(folder)
}

func writeProjectFile(t *testing.T, file string, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func unverifiedSkips(result Result) []string {
	files := []string{}
	for _, skipped := range result.SkippedFiles {
		if strings.Contains(skipped.Reason, "parent could not be verified") {
			files = append(files, skipped.File)
		}
	}
	return files
}

func TestTrackedReadsNeedAContainedParent(t *testing.T) {
	folder := trackedProject(t, map[string]string{
		"workspace/generated/reviewed/Preview.vue": `<template lang="pug">p Preview</template>`,
		"workspace/Healthy.vue":                    "<template><p>Preview</p></template>",
		"Dockerfile":                               "FROM scratch\n",
	})
	root := folder + "/workspace"
	result := ScanProjectFiles(Options{
		FS: redirectedFS{osvfs.FS(), root + "/generated/reviewed", folder + "/outside"}, CurrentDirectory: root, Roots: []string{root},
	})
	if skipped := unverifiedSkips(result); len(result.SkippedFiles) != 1 || len(skipped) != 1 ||
		!strings.HasSuffix(skipped[0], "generated/reviewed/Preview.vue") {
		t.Errorf("skipped = %+v", result.SkippedFiles)
	}
	if result.ScannedFiles != 2 {
		t.Errorf("the healthy component and the shared Dockerfile give %d scanned files", result.ScannedFiles)
	}
}

func TestUnverifiedTrackedInfrastructureActivatesSecurityAndReportsOnlyInScopeOmissions(t *testing.T) {
	folder := trackedProject(t, map[string]string{"configs/Dockerfile": "FROM scratch\n"})
	tracked := folder + "/configs/Dockerfile"
	options := Options{FS: redirectedFS{osvfs.FS(), folder + "/configs", folder + "-outside"}, CurrentDirectory: folder, Roots: []string{folder}}
	if !HasInfrastructureFiles(options, folder) {
		t.Error("an unverified Dockerfile does not activate security")
	}
	inScope := func(file string) bool { return strings.HasSuffix(filepath.ToSlash(file), "configs/Dockerfile") }
	options.IsChangedFile = inScope
	if result := ScanProjectFiles(options); result.ScannedFiles != 0 || len(unverifiedSkips(result)) != 1 {
		t.Errorf("in scope: %d scanned, skipped %+v", result.ScannedFiles, result.SkippedFiles)
	}
	options.IsChangedFile = func(string) bool { return false }
	if result := ScanProjectFiles(options); result.SkippedFiles != nil {
		t.Errorf("unchanged: %+v", result.SkippedFiles)
	}
	options.IsChangedFile = nil
	options.IsIgnored = func(file string, _ bool) bool { return filepath.ToSlash(file) == tracked || inScope(file) }
	if result := ScanProjectFiles(options); result.SkippedFiles != nil {
		t.Errorf("ignored: %+v", result.SkippedFiles)
	}
}

func TestAnOverlappingRootClearsAnOmissionOnlyWhenItReadsThePath(t *testing.T) {
	const component = "<template><p>Preview</p></template>"
	folder := trackedProject(t, map[string]string{"package/components/Preview.vue": component})
	writeProjectFile(t, folder+"/shared/Preview.vue", component)
	nested := folder + "/package"
	for _, roots := range [][]string{{nested, folder}, {folder, nested}} {
		result := ScanProjectFiles(Options{
			FS: redirectedFS{osvfs.FS(), nested + "/components", folder + "/shared"}, CurrentDirectory: folder, Roots: roots,
			IsChangedFile: func(file string) bool { return strings.HasSuffix(filepath.ToSlash(file), "components/Preview.vue") },
		})
		if result.ScannedFiles != 1 || result.SkippedFiles != nil || len(result.Stderr) != 0 {
			t.Errorf("%v: %d scanned, skipped %+v, stderr %v", roots, result.ScannedFiles, result.SkippedFiles, result.Stderr)
		}
	}
}

func TestTheTrackedTextPrefilterPathspecsStayBounded(t *testing.T) {
	const ignoredCount = 180
	files := map[string]string{"kept.ts": "export const sample = 1;"}
	for index := range ignoredCount {
		files["generated/file-"+strings.Repeat("x", 100)+"-"+string(rune('a'+index/26))+string(rune('a'+index%26))+".ts"] = files["kept.ts"]
	}
	folder := trackedProject(t, files)
	listed := filesci.ListProjectFiles(osvfs.FS(), folder, func(file string, subtree bool) bool {
		return !subtree && strings.Contains(filepath.ToSlash(file), "/generated/")
	}, false)
	if !slices.Equal(listed.Files, []string{folder + "/kept.ts"}) || len(listed.Exclusions.Values()) >= ignoredCount {
		t.Fatalf("%d files, %d exclusions", len(listed.Files), len(listed.Exclusions.Values()))
	}
	hits := filesci.SearchTrackedText(osvfs.FS(), folder, "sample", listed)
	if hits == nil || !hits.Has(folder+"/kept.ts") {
		t.Errorf("hits = %v", hits)
	}
}

func TestTrackedFilesBelowAClosedFolderAreReportedAsSkipped(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("folder permissions do not stop this user")
	}
	folder := trackedProject(t, map[string]string{
		"closed/inner/Preview.ts": "export const preview = 1;",
		"kept.ts":                 "export const sample = 1;",
	})
	closed := folder + "/closed"
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(closed, 0o755) })
	listed := filesci.ListProjectFiles(osvfs.FS(), folder, nil, false)
	if !slices.Equal(listed.Files, []string{folder + "/kept.ts"}) ||
		!slices.Equal(listed.UnverifiedTrackedFiles, []string{closed + "/inner/Preview.ts"}) {
		t.Errorf("files %v, unverified %v", listed.Files, listed.UnverifiedTrackedFiles)
	}
}

func TestActionsLockRequiresWorkflowsPathBoundary(t *testing.T) {
	folder := trackedProject(t, map[string]string{
		".github/workflows/actions.lock":    "{}\n",
		"foo.github/workflows/actions.lock": "{}\n",
	})
	s := &scanner{
		options:    Options{FS: osvfs.FS(), CurrentDirectory: folder, Roots: []string{folder}},
		fileSystem: newCwdFS(Options{FS: osvfs.FS(), CurrentDirectory: folder}),
	}
	lockFiles := jskit.NewMap[string, string]()
	s.filesToRead(folder, jskit.NewSet[string](), lockFiles)
	if !lockFiles.Has(folder + "/.github/workflows/actions.lock") {
		t.Errorf("expected .github/workflows/actions.lock in %v", lockFiles.Keys())
	}
	if lockFiles.Has(folder + "/foo.github/workflows/actions.lock") {
		t.Errorf("unexpected foo.github/workflows/actions.lock in %v", lockFiles.Keys())
	}
}
