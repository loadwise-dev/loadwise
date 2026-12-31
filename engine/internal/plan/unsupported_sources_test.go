package plan

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestUnsupportedScriptsLeaveInferredProgramUsable(t *testing.T) {
	root := t.TempDir()
	valid := []string{"app.jsx", "app.tsx", "lib.mjs", "types.cts", "lib.cjs", "module.mts"}
	for index, file := range valid {
		valid[index] = filepath.Join(root, file)
	}
	for _, onlyUnsupported := range []bool{false, true} {
		notes := []string{}
		run := &sourceRun{
			cwd: root, source: &workspace.Source{}, components: &sharedmisc.ComponentScripts{}, timings: &PlanTimings{},
			skipped: &coveragenotes.SkippedFiles{}, notes: &notes, stats: newStatCache(nil),
		}
		inputs := []string{filepath.Join(root, "view.cjsx"), filepath.Join(root, "module.MJSX"), filepath.Join(root, "one.ctsx"), filepath.Join(root, "two.mtsx")}
		if !onlyUnsupported {
			inputs = append(inputs, valid...)
		}
		run.scan(inputs, run.standaloneOptions(), func(string) bool { return true }, "")
		if len(run.skipped.Entries) != 4 || len(notes) != 4 {
			t.Fatalf("skips %v, notes %v", run.skipped.Entries, notes)
		}
		if first := run.skipped.Entries[0]; first.File != "view.cjsx" || !strings.Contains(first.Reason, ".cjsx") || !strings.Contains(first.Reason, "Unsupported") {
			t.Errorf("wrong skip: %v", first)
		}
		if onlyUnsupported {
			if len(run.pending) != 0 {
				t.Error("queued an empty program")
			}
		} else if len(run.pending) != 1 || !slices.Equal(run.pending[0].roots, valid) || !slices.Equal(run.pending[0].inputs, valid) {
			t.Error("expected a program containing exactly the supported roots")
		}
	}
}

func TestUnsupportedScriptsExcludedFromReliabilityFallback(t *testing.T) {
	root := t.TempDir()
	notes := []string{}
	run := &sourceRun{
		cwd: root, source: &workspace.Source{}, notes: &notes, skipped: &coveragenotes.SkippedFiles{}, check: &lwconfig.CheckOptions{},
		standaloneRoots: jskit.NewSet(root),
		fileSystem:      vfstest.FromMap(map[string]string{}, true),
		sweepFiles:      func(string) []string { return []string{"view.cjsx"} },
	}
	run.carrier = run.newCarrier()
	var coverage model.StandaloneCoverage
	run.standaloneFindings(&coverage)
	if len(run.skipped.Entries) != 1 || run.skipped.Entries[0].File != "view.cjsx" || coverage.Checked != 0 {
		t.Fatalf("skips %v coverage %v", run.skipped.Entries, coverage)
	}
}
