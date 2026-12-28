package plan

import (
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
)

// startSweepListing lists, in the background, the folders the sweeps will ask for: a listing the check has not made
// yet can take as long as a program on a large repository, so it runs beside the first programs. It returns nil when the
// sweeps list nothing, else a function that waits for the listings.
func (run *sourceRun) startSweepListing() func() map[string][]string {
	directories := append(run.scopesWithoutJs.Keys(), run.standaloneRoots.Values()...)
	if len(directories) == 0 {
		return nil
	}
	// A carrier of its own, so that a listing's notes do not reach the scan's carrier out of order.
	carrier := run.newCarrier()
	filesIn := perfanalysis.SourceSweepFiles(carrier, run.scopesWithoutJs, run.standaloneRoots, run.knownListings)
	listed := map[string][]string{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A listing that fails is left to the sweep, which lists the folder again and fails where it always has.
		defer func() { _ = recover() }()
		for _, directory := range directories {
			if _, known := listed[directory]; known {
				continue
			}
			listing := filesIn(directory)
			// A listing that notes something, such as an unreadable folder, is also left to the sweep.
			if len(carrier.directoryFailures) > 0 || len(carrier.program.TakeKeyedNotes()) > 0 {
				return
			}
			listed[directory] = listing
		}
	}()
	return func() map[string][]string {
		<-done
		return listed
	}
}

// knownListings answers with the working tree's listing, which the planner shares: having Git list the untracked files
// again takes seconds on a large repository. A folder without a clean listing is left to Git (nil), whose answer or
// failure the sweep reports.
func (run *sourceRun) knownListings(directory string) *model.GitEntries {
	listing, ok := run.tree.CleanListing(directory)
	if !ok {
		return nil
	}
	links := jskit.NewSet[string]()
	for link := range listing.Links {
		links.Add(link)
	}
	return &model.GitEntries{Entries: listing.Entries, Links: links}
}

// preferListed answers from the background listings and lists the other folders with filesIn.
func preferListed(listing func() map[string][]string, filesIn func(string) []string) func(string) []string {
	if listing == nil {
		return filesIn
	}
	return func(directory string) []string {
		if known, ok := listing()[directory]; ok {
			return known
		}
		return filesIn(directory)
	}
}

// withoutAppleDouble leaves macOS metadata companions out of a sweep, as the inventory does.
func withoutAppleDouble(filesIn func(string) []string) func(string) []string {
	return func(directory string) []string {
		return slices.DeleteFunc(slices.Clone(filesIn(directory)), func(relative string) bool {
			return files.IsAppleDouble(filepath.Join(directory, relative))
		})
	}
}
