package checkrun

import (
	"os"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
)

// projectConfig is projectConfig of lib/shared/workspaces.ts: the folder's tsconfig.json, else its jsconfig.json,
// that is a file; "" when neither is.
func projectConfig(directory string) string {
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		candidate := filepath.Join(directory, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

// projectPath is projectPath of check.ts: the checked folder relative to the working directory, both with links
// resolved, with forward slashes; "." for the working directory.
func (c *Context) projectPath(directory string) (string, error) {
	from, fromOK := realpath(c.Options.Cwd)
	to, toOK := realpath(directory)
	if !fromOK || !toOK {
		return "", unsupported("a working directory or project folder without a real path")
	}
	if relative := c.Env.Path.RelativePosix(c.Options.Cwd, from, to); relative != "" {
		return relative, nil
	}
	return ".", nil
}

// fixFacts settles what printCheckTextReport asks about the project only when the check found automatic fixes:
// usesReadOnlyProjects and, when a preview command would be printed, hasCompleteFixCoverage.
func (c *Context) fixFacts(options *text.CheckOptions, runs []*text.ChildRun, exitCode int) error {
	hasAutomaticFixes, complete := false, exitCode != invalidInputCode
	for _, run := range runs {
		hasAutomaticFixes = hasAutomaticFixes || (run != nil && run.HasAutomaticFixes)
		complete = complete && run != nil
	}
	if !hasAutomaticFixes {
		return nil
	}
	check := c.Plan.Check
	directory := check.Directory
	sourceSelected := c.selectsSourceChecker()
	rootConfig := projectConfig(directory) != ""
	readOnly, err := c.usesReadOnlyProjects()
	if err != nil {
		return err
	}
	options.UsesReadOnlyProjects = readOnly
	if !complete || options.UsesReadOnlyProjects {
		return nil
	}
	if _, preview := text.PreviewCommand(*options); !preview {
		return nil
	}
	options.CompleteFixCoverage = true
	if sourceSelected && !rootConfig {
		gap, err := c.hasFixCoverageGap(directory)
		if err != nil {
			return err
		}
		options.CompleteFixCoverage = !gap
	}
	return nil
}

// usesReadOnlyProjects is usesReadOnlyProjects of check.ts: the source checkers read projects they inferred.
func (c *Context) usesReadOnlyProjects() (bool, error) {
	check := c.Plan.Check
	directory := check.Directory
	if !c.selectsSourceChecker() || check.Values.Config != nil || len(check.Values.Workspace) > 0 ||
		projectConfig(directory) != "" || lwconfig.ProjectConfigFile(directory) != "" {
		return false, nil
	}
	return c.hasConventionalProjects(directory)
}

// hasConventionalProjects is conventionalProjects(directory).length > 0 of lib/shared/conventional-projects.ts for a
// folder without a tsconfig.json, jsconfig.json or Loadwise config.
func (c *Context) hasConventionalProjects(directory string) (bool, error) {
	facts, err := c.checkFolder(directory)
	return facts.ConventionalProjects, err
}

// hasFixCoverageGap is requireFixCoverage of check.ts throwing for a folder without a tsconfig.json or
// jsconfig.json: uncheckedWorkspaces(directory) is not empty, or configlessCoverage(directory) skipped sources.
func (c *Context) hasFixCoverageGap(directory string) (bool, error) {
	facts, err := c.checkFolder(directory)
	return facts.CoverageGap, err
}

// checkedFolder is one checkFolder answer.
type checkedFolder struct {
	directory string
	facts     workspace.CheckFolder
	err       error
}

// checkFolder asks the planner's discovery about the folder; a listing that fails falls back to the JavaScript,
// whose hasCompleteFixCoverage and usesReadOnlyProjects react to the thrown error differently.
func (c *Context) checkFolder(directory string) (workspace.CheckFolder, error) {
	if c.Plan.CheckFolder == nil {
		return workspace.CheckFolder{}, unsupported("automatic fixes in a folder without a project config")
	}
	if known := c.folderFacts; known != nil && known.directory == directory {
		return known.facts, known.err
	}
	facts, err := c.Plan.CheckFolder(directory)
	if err != nil {
		err = unsupported("a folder whose file listing failed (%s)", err.Error())
	}
	c.folderFacts = &checkedFolder{directory: directory, facts: facts, err: err}
	return facts, err
}
