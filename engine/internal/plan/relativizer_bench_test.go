package plan

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/cachedvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// The generated-path check of standaloneFindings, over files eight folders below their project root.
func BenchmarkStandaloneRelativePaths(b *testing.B) {
	root := b.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte("{}"), 0o644); err != nil {
		b.Fatal(err)
	}
	var files []string
	for index := range 2000 {
		files = append(files, filepath.Join(root, "a", "b", "c", "d", "e", "f", "g", fmt.Sprint(index%50), fmt.Sprint(index)+".js"))
	}
	run := &sourceRun{cwd: root, fileSystem: cachedvfs.From(osvfs.FS()), check: &lwconfig.CheckOptions{}}
	for _, shared := range []bool{false, true} {
		b.Run(fmt.Sprintf("shared roots %v", shared), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				carrier := run.newCarrier()
				if shared {
					carrier.program.FS = carrier
				}
				for _, file := range files {
					requestnode.RelativeToProject(carrier, file, false)
				}
			}
		})
	}
}
