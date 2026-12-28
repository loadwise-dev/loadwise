package analysis

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// As in the cold scan, each worker has a private Program over the same disk snapshot.
type testPathWorker struct {
	vfs.FS
	program *rule.Program
	probes  int
}

func newTestPathWorker(files vfs.FS, scan *rule.Scan) *testPathWorker {
	worker := &testPathWorker{FS: files}
	worker.program = &rule.Program{Scan: scan, FS: worker}
	return worker
}

func (worker *testPathWorker) LoadwiseScan() *rule.Scan       { return worker.program.Scan }
func (worker *testPathWorker) LoadwiseProgram() *rule.Program { return worker.program }

func (worker *testPathWorker) FileExists(name string) bool {
	if strings.HasPrefix(name, "/repo/src/") {
		worker.probes++
	}
	return worker.FS.FileExists(name)
}

func TestWorkerPackageRootProbes(t *testing.T) {
	files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}"}, true)
	probes := func(shared bool) int {
		scan := &rule.Scan{CurrentDirectory: "/repo", SharesDiskAnswers: shared}
		paths := &TestPaths{}
		total := 0
		for i := range 16 {
			worker := newTestPathWorker(files, scan)
			file := fmt.Sprintf("/repo/src/nested/feature/%d.ts", i)
			if got := paths.Kind(worker, file, "tests/fallback.ts"); got != sharedmisc.TestPathNone {
				t.Fatalf("unexpected test kind %q", got)
			}
			total += worker.probes
		}
		return total
	}
	separate, shared := probes(false), probes(true)
	t.Logf("project marker probes below src across 16 workers: separate %d, shared %d", separate, shared)
	if shared == 0 || separate != 16*shared {
		t.Fatal("expected a single ancestor walk on the shared snapshot")
	}
}

func TestWorkerPackageRootScope(t *testing.T) {
	common := vfstest.FromMap(map[string]string{"/repo/package.json": "{}"}, true)
	scan := &rule.Scan{CurrentDirectory: "/repo", SharesDiskAnswers: true}
	paths := &TestPaths{}
	var workers sync.WaitGroup
	for i := range 12 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			worker := newTestPathWorker(common, scan)
			file := fmt.Sprintf("/repo/src/%d.spec.ts", i)
			if got := paths.Kind(worker, file, "src/ordinary.ts"); got != sharedmisc.TestPathTestFile {
				t.Errorf("unexpected test kind %q", got)
			}
		}()
	}
	workers.Wait()
	// An overlay referring to the same program can have a different set of markers.
	owner := newTestPathWorker(common, scan)
	empty := vfstest.FromMap(map[string]string{}, true)
	overlay := &testPathWorker{FS: empty, program: owner.program}
	if got := paths.Kind(overlay, "/repo/src/overlay.ts", "fallback.spec.ts"); got != sharedmisc.TestPathTestFile {
		t.Fatalf("used a different filesystem's project root: %q", got)
	}
	otherScan := &rule.Scan{CurrentDirectory: "/repo", SharesDiskAnswers: true}
	otherPaths := &TestPaths{}
	for fallback, want := range map[string]sharedmisc.TestPathKind{"fixture.spec.ts": sharedmisc.TestPathTestFile, "ordinary.ts": sharedmisc.TestPathNone} {
		other := newTestPathWorker(empty, otherScan)
		if got := otherPaths.Kind(other, "/repo/src/file.ts", fallback); got != want {
			t.Fatalf("new scan, fallback %q: got %q, want %q", fallback, got, want)
		}
	}
}
