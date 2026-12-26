package system

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func TestUnopenedDirectories(t *testing.T) {
	stderr := "warning: in the working copy of 'a.ts', LF will be replaced by CRLF\n" +
		"warning: could not open directory 'src/it's/': Permission denied\n" +
		"warning: could not open directory 'other/': Permission denied\n"
	for prefix, want := range map[string][]string{
		"":            {"src/it's", "other"},
		"src/\n":      {"it's", "."},
		"src/it's/\n": {".", "."},
		"unrelated/":  {".", "."},
	} {
		if got := UnopenedDirectories(stderr, func() string { return prefix }); !slices.Equal(got, want) {
			t.Errorf("below %q: got %q, want %q", prefix, got, want)
		}
	}
	top := "warning: could not open directory './': Permission denied\n"
	if got := UnopenedDirectories(top, func() string { return "" }); !slices.Equal(got, []string{"."}) {
		t.Errorf("the top folder: got %q", got)
	}
	for _, unnamed := range []string{"src/" + strings.Repeat("deep/", 1000), "src/line\nbreak/': Permission denied"} {
		stderr := "warning: could not open directory '" + unnamed + "\n"
		if got := UnopenedDirectories(stderr, func() string { return "" }); !slices.Equal(got, []string{"."}) {
			t.Errorf("a warning without a whole name: got %q", got)
		}
	}
	UnopenedDirectories("warning: something else\n", func() string {
		t.Error("asked Git for the prefix without a warning about a folder")
		return ""
	})
}

func TestListFilesRecordsEveryFolderGitWarnsAbout(t *testing.T) {
	defer scanservice.EnableGit()()
	root := t.TempDir()
	for _, folder := range []string{"src", "node_modules/a"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	status := 0
	stderr := ""
	for _, name := range []string{"src", "gone", "node_modules/a"} {
		stderr += "warning: could not open directory '" + name + "/': Permission denied\n"
	}
	skipped := []model.SkippedFile{}
	_, err := ListFiles(osvfs.FS(), filepath.ToSlash(root), InventoryOptions{Coverage: &InventoryCoverage{SkippedFiles: &skipped},
		listWorkingTree: func(string) GitResult { return GitResult{OK: true, Status: &status, Stderr: stderr} }})
	want := []model.SkippedFile{
		{File: filepath.Join(root, "src"), Reason: "Could not list directory (not opened by Git)"},
		{File: filepath.Join(root, "gone"), Reason: "Could not list directory (ENOENT)"},
	}
	if err != nil || !slices.Equal(skipped, want) {
		t.Errorf("recorded %+v (%v), want %+v", skipped, err, want)
	}
}
