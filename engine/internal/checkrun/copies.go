package checkrun

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/authorship"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// copyJudge judges the findings of the performance, reliability and accessibility reports, as the maintainability
// scan judges its own. The project is listed only when a finding asks about it.
func (c *Context) copyJudge(scan *plan.SourceScan) *authorship.Judge {
	root := c.Env.Resolve(scan.Source.Directory)
	return authorship.NewJudge(c.Env.FS, root, func() []string {
		defer scanservice.EnableGit()()
		return c.projectFiles(root, scan.Listing)
	})
}

// projectFiles takes the planner's listing where it has one: walking a large project a second time costs more than
// the whole judgement.
func (c *Context) projectFiles(root string, listing model.GitEntrySource) []string {
	if listing != nil {
		if listed := listing(root); listed != nil {
			files := slices.DeleteFunc(slices.Clone(listed.Entries), sharedmisc.IsVendoredMinified)
			slices.Sort(files)
			return files
		}
	}
	// A project that cannot be listed is judged from each file alone.
	files, _ := system.ListFiles(c.Env.FS, root, system.InventoryOptions{})
	return files
}

// markCopies gives the findings in files the project does not author a contextual reason. Findings and reports
// spell files relative to the working directory, and the judge relative to the project.
func (c *Context) markCopies(judge *authorship.Judge, directory string, report *jsv.Object) {
	root := c.Env.Resolve(directory)
	inProject := func(file string) string {
		return c.Env.Path.RelativePosix(c.Env.Cwd, root, c.Env.Resolve(file))
	}
	for _, finding := range finish.Findings(report) {
		file, ok := finding.Get("file").(string)
		if !ok || jsv.Truthy(finding.Get("contextualReason")) {
			continue
		}
		if relative := inProject(file); !strings.HasPrefix(relative, "../") {
			if reason := judge.Verdict(finding.Str("ruleId"), relative, relatedPaths(finding, inProject)); reason != "" {
				finding.Set("contextualReason", reason)
			}
		}
	}
}

func relatedPaths(finding *jsv.Object, inProject func(file string) string) []string {
	paths := []string{}
	related, _ := finding.Get("related").([]any)
	for _, location := range related {
		if object, ok := location.(*jsv.Object); ok {
			file, _ := object.Get("file").(string)
			paths = append(paths, inProject(file))
		}
	}
	return paths
}
