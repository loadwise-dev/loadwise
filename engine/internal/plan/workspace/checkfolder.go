package workspace

// CheckFolder is what runCheck of lib/shared/check.ts asks about the checked folder once its scan found automatic
// fixes.
type CheckFolder struct {
	// ConventionalProjects is conventionalProjects(directory).length > 0 (usesReadOnlyProjects).
	ConventionalProjects bool
	// CoverageGap is requireFixCoverage throwing for a folder without a project config: uncheckedWorkspaces(directory)
	// is not empty, or configlessCoverage(directory) skipped sources.
	CoverageGap bool
}

// CheckFolderFacts computes CheckFolder for directory, listing files with lister.
func CheckFolderFacts(cwd, directory string, lister Lister) (facts CheckFolder, err error) {
	p := newPlanner(cwd, Options{Lister: lister})
	err = run(func() {
		facts.ConventionalProjects = len(p.conventionalProjects(directory)) > 0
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
				facts.CoverageGap = true
				return
			}
		}
		if coverage := p.configlessCoverage(directory, p.listFiles); coverage != nil && len(coverage.skippedSources) > 0 {
			facts.CoverageGap = true
		}
	})
	return facts, err
}
