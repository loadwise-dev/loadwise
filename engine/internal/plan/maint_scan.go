package plan

import (
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// MaintScan is what the maint child holds once its engine scan is answered and scanProject has run up to the sort:
// the report scanInGo returns without its source details (withoutSourceDetails), the preview inputs for the site
// fixes, and everything the child printed so far. The scan runs in the background; Wait blocks until it is done.
type MaintScan struct {
	done chan struct{}

	// Root is the scanned folder (path.resolve(directory)); Directory is the directory argument as the child got it.
	Root      string
	Directory string
	// Stderr are the lines the child printed up to the end of scanProject: settings and listing notes, the engine's
	// notes and the note that every source file is ignored.
	Stderr []string
	// Settings are the child's loadSettings; Ignore its --ignore ids.
	Settings *lwconfig.Settings
	Ignore   []string
	// Boundaries are policy.boundaries.
	Boundaries []model.FolderBoundary
	// WorkspaceFolders are the root-relative --workspace folders; nil without --workspace.
	WorkspaceFolders []string
	// Report is the scan's report: mode "source", the coverage counts and the findings, whose keys the engine marked
	// undefined are Undefined.
	Report *jsv.Object
	// IdentifierIndex, IdentifierWitnesses and ProjectFiles are the PreviewInputs; nil when undefined.
	IdentifierIndex     map[string]string
	IdentifierWitnesses map[string][]string
	ProjectFiles        []string
	// Err is a failure Node reports before the scan ends (invalid config or project); Unsupported is set instead when
	// the child does something this port does not reproduce. Neither leaves the other fields set.
	Err         *Error
	Unsupported string
	// Failure is the message of a scan the engine failed, with Unsupported.
	Failure string
	// NothingToCheck is a failure for lack of sources in a project that has none, and not one whose sources the scan missed.
	NothingToCheck bool
	Timings        MaintTimings

	tree *files.WorkingTree
}

// MaintTimings are where the maint child spent its time in the background.
type MaintTimings struct {
	Listing, Marshal, Engine, Answer time.Duration
}

// Wait blocks until the scan is done and returns it.
func (scan *MaintScan) Wait() *MaintScan {
	<-scan.done
	return scan
}

// ListProject is listFiles(root) of lib/maintainability/cli/inputs.ts, which a private-method fix lists again when
// the scan gave it no project files; false when the listing skipped a file.
func (scan *MaintScan) ListProject() ([]string, bool) {
	coverage := &files.Coverage{}
	listed, err := files.List(scan.Root, files.Options{Coverage: coverage, Shared: scan.tree})
	if err != nil || len(coverage.SkippedFiles) > 0 {
		return nil, false
	}
	return listed, true
}
