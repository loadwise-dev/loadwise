package orm

import (
	"fmt"
	"runtime"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// Cases of test/reliability/standalone-sources.test.ts.

func TestAConfigNamedOnTheCommandLineFollowsTheFileCasePolicy(t *testing.T) {
	// Windows file keys ignore case whatever the file system answers.
	sensitiveFolders := 2
	if runtime.GOOS == "windows" {
		sensitiveFolders = 1
	}
	for caseSensitive, want := range map[bool]int{true: sensitiveFolders, false: 1} {
		folders := SweptFolders(vfstest.FromMap(map[string]string{}, caseSensitive), VisitedConfig{
			Config: "/repo/tsconfig.json", Explicit: true, FileNames: []string{"/repo/src/a.ts", "/repo/SRC/nested/b.ts"},
		})
		if len(folders) != want {
			t.Errorf("case sensitive %v: %v", caseSensitive, folders)
		}
	}
}

func TestAConfigNamedOnTheCommandLineKeepsSiblingFoldersAndSkipsNestedOnes(t *testing.T) {
	var siblings, fileNames []string
	for index := range 200 {
		folder := fmt.Sprintf("/repo/packages/package-%03d", index)
		siblings = append(siblings, folder)
		fileNames = append(fileNames, folder+"/nested/child.ts", folder+"/index.js", folder+"/other.ts")
	}
	folders := SweptFolders(vfstest.FromMap(map[string]string{}, true),
		VisitedConfig{Config: "/repo/tsconfig.json", Explicit: true, FileNames: fileNames})
	if !slices.Equal(folders, siblings) {
		t.Errorf("swept %d folders: %v", len(folders), folders)
	}
}

func TestAFolderInputSweepsItselfAndAWholeMonorepoSweepsTheRepository(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/.git/HEAD":                "",
		"/repo/packages/a/tsconfig.json": "{}",
	}, true)
	config := "/repo/packages/a/tsconfig.json"
	for scope, want := range map[string]string{"/repo/packages/a": "/repo/packages/a", "": "/repo"} {
		folders := SweptFolders(fileSystem, VisitedConfig{Config: config, Scope: scope})
		if !slices.Equal(folders, []string{want}) {
			t.Errorf("scope %q: %v", scope, folders)
		}
	}
}
