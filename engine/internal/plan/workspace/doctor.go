package workspace

import (
	"errors"
	"maps"
	"slices"
)

// ErrSelector says a --workspace selector names no package of the project.
var ErrSelector = errors.New("no workspace matches the selector")

// DoctorWorkspaces is the workspace list `loadwise editor doctor` shows: every declared package, those with their own
// config first, narrowed to the selectors; Config is "" for a package without one. caller is the working directory.
// An unreadable manifest fails the list without selectors and only drops that package with them.
func DoctorWorkspaces(caller, root string, selectors []string) (found []Package, err error) {
	p := newPlanner(caller, Options{Project: root})
	notes := []string{}
	p.notes = &notes
	var all []Package
	if err := run(func() {
		list := p.discoverResolvedWorkspaces(root)
		all = list.packages
		for _, member := range list.withoutConfig {
			all = append(all, Package{Directory: member})
		}
	}); err != nil {
		return nil, err
	}
	unreadable := slices.Collect(maps.Keys(p.unreadableManifests))
	if len(unreadable) > 0 && len(selectors) == 0 {
		return nil, errors.New("a workspace manifest could not be read")
	}
	all = slices.DeleteFunc(all, func(member Package) bool {
		return slices.Contains(unreadable, member.Directory.Directory) || !p.workspaceBoundary(root)(member.Directory.Directory)
	})
	if len(selectors) == 0 {
		return all, nil
	}
	byDirectory := map[string]Package{}
	candidates := make([]string, len(all))
	for index, member := range all {
		candidates[index] = member.Directory.Directory
		byDirectory[member.Directory.Directory] = member
	}
	err = run(func() {
		read := func(directory string) Directory { return byDirectory[directory].Directory }
		for _, selected := range p.scopedWorkspaceDirectories(root, selectors, candidates, p.workspaceBoundary(root), read) {
			found = append(found, byDirectory[selected.Directory])
		}
	})
	if err != nil {
		if len(unreadable) > 0 {
			return nil, err
		}
		return nil, ErrSelector
	}
	return found, nil
}
