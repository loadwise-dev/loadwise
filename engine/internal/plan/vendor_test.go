package plan

import (
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestStandaloneVendorDirectoryAboveProject(t *testing.T) {
	root := filepath.Join(t.TempDir(), "vendor", "app")
	run := &sourceRun{
		cwd:             root,
		check:           &lwconfig.CheckOptions{},
		source:          &workspace.Source{},
		skipped:         &coveragenotes.SkippedFiles{},
		standaloneRoots: jskit.NewSet(root),
		sweepFiles: func(string) []string {
			return []string{"src/file.js", "vendor/lib.js", "src/file.min.js"}
		},
		// Stop at the file filter so the test needs no engine.
		onlyFiles: func(file string) bool {
			if filepath.Base(file) != "file.js" {
				t.Errorf("unexpected standalone candidate %q", file)
			}
			return false
		},
	}
	run.carrier = run.newCarrier()
	var coverage model.StandaloneCoverage
	run.standaloneFindings(&coverage)
	if coverage.Excluded != 1 {
		t.Fatalf("expected the filter to receive one source, got %d", coverage.Excluded)
	}
}
