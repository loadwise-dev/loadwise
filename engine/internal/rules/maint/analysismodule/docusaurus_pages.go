package analysismodule

import (
	"path"
	"slices"
	"strings"
)

// compiledPage is whether a compiler is known to read a page as a module. Docusaurus takes .md pages as MDX too.
func compiledPage(project scannedProject, inventory []string) func(file string) bool {
	compiledMDX := compiledMDX(project, inventory)
	var sites []string
	for _, file := range inventory {
		if docusaurusConfigName(path.Base(file)) {
			sites = append(sites, path.Dir(file))
		}
	}
	return func(file string) bool {
		if strings.HasSuffix(file, ".md") {
			return slices.Contains(sites, ".") || insideAny(file, sites)
		}
		return compiledMDX(file)
	}
}

func docusaurusConfigName(name string) bool { return strings.HasPrefix(name, "docusaurus.config.") }
