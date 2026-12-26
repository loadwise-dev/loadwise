package workspace

import "slices"

// CheckFolder is what runCheck of lib/shared/check.ts asks about the checked folder once its scan found automatic
// fixes.
type CheckFolder struct {
	// ConventionalProjects is true when the source checkers read projects or packages they inferred
	// (usesReadOnlyProjects).
	ConventionalProjects bool
	// CoverageGap is requireFixCoverage throwing for a folder without a project config: uncheckedWorkspaces(directory)
	// is not empty, or configlessCoverage(directory) skipped sources.
	CoverageGap bool
	// FixCoverage is what requireFixCoverage names: the uncheckedWorkspaces and whether configlessCoverage skipped
	// sources. Only a scan for fixes asks, so it lists no more than asked.
	FixCoverage func() (unchecked []string, skippedSources bool, err error)
	// Unconfigured is what the text report says of a checker skipped for lack of a config.
	Unconfigured func() (UnconfiguredSources, error)
}

// UnconfiguredSources are the files under a folder that no config covers.
type UnconfiguredSources struct {
	Scripts       bool
	NestedConfigs bool
}

// CheckFolderFacts computes CheckFolder for directory, listing files with lister.
func CheckFolderFacts(cwd, directory string, lister Lister) (facts CheckFolder, err error) {
	p := newPlanner(cwd, Options{Lister: lister})
	err = run(func() {
		facts.ConventionalProjects = p.hasInferredSources(directory)
		unchecked, skippedSources := p.fixCoverage(directory, true)
		facts.CoverageGap = len(unchecked) > 0 || skippedSources
	})
	facts.FixCoverage = func() (unchecked []string, skippedSources bool, err error) {
		err = run(func() { unchecked, skippedSources = p.fixCoverage(directory, false) })
		return unchecked, skippedSources, err
	}
	facts.Unconfigured = func() (UnconfiguredSources, error) {
		listing, err := lister.List(ListRequest{Dir: directory, CollectSkipped: true})
		if err != nil {
			return UnconfiguredSources{}, err
		}
		return UnconfiguredSources{
			Scripts: mayHoldSources(listing),
			NestedConfigs: slices.ContainsFunc(listing.Files, func(file string) bool {
				return slices.Contains(projectConfigNames, posixBase(file))
			}),
		}, nil
	}
	return facts, err
}

// fixCoverage names the workspace packages without a config whose sources are left unread, only the first of them
// with firstGapOnly, and says whether sources under nested project configs are.
func (p *planner) fixCoverage(directory string, firstGapOnly bool) (unchecked []string, skippedSources bool) {
	discovered := p.discoverWorkspaces(directory, nil)
	directories := []string{}
	for _, workspace := range discovered.packages {
		directories = append(directories, workspace.Directory.Directory)
	}
	for _, workspace := range discovered.withoutConfig {
		directories = append(directories, workspace.Directory)
	}
	for _, workspace := range discovered.withoutConfig {
		if len(p.workspacePackageCoverage(workspace.Directory, directories, p.listFiles).skippedSources) > 0 {
			unchecked = append(unchecked, workspace.Name)
			if firstGapOnly {
				return unchecked, false
			}
		}
	}
	coverage := p.configlessCoverage(directory, p.listFiles)
	return unchecked, coverage != nil && len(coverage.skippedSources) > 0
}
