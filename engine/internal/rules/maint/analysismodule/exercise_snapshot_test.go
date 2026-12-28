package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type cachedExerciseFS struct {
	vfs.FS
	current vfs.FS
}

func (cached cachedExerciseFS) UncachedFS() vfs.FS { return cached.current }

func TestExerciseSnapshotRechecksUncachedInventoryWithoutGit(t *testing.T) {
	files := map[string]string{
		"/repo/lesson.info.yml": "fixes: []",
		"/repo/lesson_1.ts":     "export const answer = 42",
	}
	cached := cachedExerciseFS{FS: vfstest.FromMap(files, true), current: vfstest.FromMap(files, true)}
	host := ScanHost{WithoutGit: true}
	stable := host.exerciseSnapshot(cached, "/repo", []string{"lesson.info.yml", "lesson_1.ts"}, true)
	if stable == nil || !stable() {
		t.Fatal("unchanged inventory should remain stable")
	}
	if err := cached.current.WriteFile("/repo/importer.ts", "import './lesson_1'"); err != nil {
		t.Fatal(err)
	}
	if stable() {
		t.Fatal("new importer must invalidate the exercise snapshot")
	}
}
