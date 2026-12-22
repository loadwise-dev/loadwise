package analysismodule

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Files a framework loads by folder or file name, so no import names them. Each convention applies
// only to a package that depends on the framework.
var (
	nuxtConvention   = jsre.MustCompile(`^(?:app\/)?(?:composables|utils|plugins|layouts|middleware)\/|^server\/(?:api|routes|middleware|plugins)\/`, "")
	svelteConvention = jsre.MustCompile(`^src\/(?:hooks(?:\.(?:server|client))?|params(?:\/[\w-]+)?)\.[cm]?[jt]s$`, "")
	astroConvention  = jsre.MustCompile(`^src\/(?:middleware(?:\/index)?|content\/config|content\.config)\.[cm]?[jt]s$`, "")
	// expo-router makes a route of every file under app/.
	expoRouterConvention = jsre.MustCompile(`^(?:src\/)?app\/`, "")
)

// frameworkConvention is `frameworkConventions[name]`, nil for a name that is not an own key.
func frameworkConvention(name string) *jsre.Regexp {
	switch name {
	case "nuxt":
		return nuxtConvention
	case "@sveltejs/kit":
		return svelteConvention
	case "astro":
		return astroConvention
	case "expo-router":
		return expoRouterConvention
	}
	return nil
}

// conventionFrameworks: the frameworks with file conventions among a package's dependency names.
func conventionFrameworks(dependencyNames []string) *jskit.Set[string] {
	frameworks := jskit.NewSet[string]()
	for _, name := range dependencyNames {
		if frameworkConvention(name) != nil {
			frameworks.Add(name)
		}
	}
	return frameworks
}

// isFrameworkConventionFile: whether a package-relative file is one its frameworks load by convention. frameworks is
// nil when the TS passes undefined.
func isFrameworkConventionFile(frameworks *jskit.Set[string], relativeFile string) bool {
	if frameworks == nil {
		return false
	}
	for _, framework := range frameworks.Values() {
		if frameworkConvention(framework).Test(relativeFile) {
			return true
		}
	}
	return false
}
