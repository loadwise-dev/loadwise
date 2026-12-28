package plan

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func isMaintSource(file string) bool { return isSourceInput(file) || isOtherSource(file) }

// missedSources says whether a scan that found no source may have passed over some, so that the project is not reported
// as one without sources. It is only asked after such a scan.
func (run *maintRun) missedSources(planned *maintPlanned) bool {
	if planned.unreadable {
		return true
	}
	tree := run.scan.tree
	// The settings may exclude every source by mistake.
	if planned.filtered && holdsSource(files.SomeFile(run.root, isMaintSource, nil, nil, tree)) {
		return true
	}
	// Git lists nothing of a folder that an outer repository ignores.
	if len(planned.inventory) == 0 && holdsSource(files.SomeFileOnDisk(run.root, isMaintSource, tree)) {
		return true
	}
	return slices.ContainsFunc(planned.links, func(link string) bool { return run.leadsToSource(link) })
}

// holdsSource is a search for a source, where one that fails has not shown that there is none.
func holdsSource(found bool, err error) bool { return found || err != nil }

// leadsToSource says whether a link leads out of the project to a source or to a folder with one. The target of a link
// that stays inside was listed itself.
func (run *maintRun) leadsToSource(link string) bool {
	path := filepath.Join(run.root, link)
	info, err := observed.Stat(path)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	target, err := observed.Realpath(path)
	if err != nil {
		return true
	}
	if root, err := observed.Realpath(run.root); err == nil && system.IsPathInsideOrEqual(root, target) {
		return false
	}
	if !info.IsDir() {
		return isMaintSource(link)
	}
	return holdsSource(files.SomeFile(target, isMaintSource, nil, nil, run.scan.tree))
}
