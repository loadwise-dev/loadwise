package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Files a framework loads by folder or file name, so no import names them. Each convention applies
// only to a package that depends on the framework.
var (
	nextHandlerExports = []string{
		"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS",
		"config", "generateStaticParams", "dynamic", "dynamicParams", "revalidate", "fetchCache",
		"preferredRegion", "runtime", "maxDuration", "experimental_ppr",
	}
	nuxtConvention          = jsre.MustCompile(`^(?:app\/)?(?:composables|utils|plugins|layouts|middleware)\/|^server\/(?:api|routes|middleware|plugins)\/|^modules\/[^\/]+(?:\/index)?\.[cm]?[jt]s$`, "")
	svelteConvention        = jsre.MustCompile(`^src\/(?:hooks(?:\.(?:server|client))?|env|params(?:\/[\w-]+)?|service-worker|instrumentation\.server)\.[cm]?[jt]s$`, "")
	astroConvention         = jsre.MustCompile(`^src\/(?:middleware(?:\/index)?|content\/config|content\.config|actions\/index)\.[cm]?[jt]s$`, "")
	nextConvention          = jsre.MustCompile(`^(?:src\/)?(?:proxy|instrumentation-client|mdx-components)\.[jt]sx?$`, "")
	nextIntlConvention      = jsre.MustCompile(`^(?:src\/)?i18n\/request\.[jt]sx?$`, "")
	nodeConfigConvention    = jsre.MustCompile(`^config\/[\w.-]+\.[cm]?[jt]s$`, "")
	analogConvention        = jsre.MustCompile(`^src\/server\/(?:routes|middleware|plugins)\/`, "")
	eggConvention           = jsre.MustCompile(`^app\/(?:extend|service|controller|middleware|schedule)\/|^config\/(?:config|plugin)(?:\.\w+)?\.[jt]s$`, "")
	thinkConvention         = jsre.MustCompile(`^src\/(?:extend|logic|service)\/`, "")
	emberConvention         = jsre.MustCompile(`^app\/(?:(?:app|router)|(?:adapters|controllers|initializers|instance-initializers|models|routes|serializers|services|transforms)\/.+)\.[jt]s$`, "")
	tanstackStartConvention = jsre.MustCompile(`^src\/(?:router|start|client|server)\.[jt]sx?$`, "")
	// expo-router makes a route of every file under app/.
	expoRouterConvention = jsre.MustCompile(`^(?:src\/)?app\/`, "")
	// Docusaurus replaces its own theme components, whose names start with a capital, with files of the same path. A
	// helper beside them is loaded only when something imports it.
	docusaurusConvention = jsre.MustCompile(`^src\/theme\/(?:(?:[A-Z]\w*\/)*[A-Z]\w*|(?:[A-Z]\w*\/)+index|prism-include-languages)\.[jt]sx?$`, "")
	vitestConvention     = jsre.MustCompile(`\.bench\.[cm]?[jt]sx?$`, "")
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
	case "next":
		return nextConvention
	case "next-intl":
		return nextIntlConvention
	case "@tanstack/react-start":
		return tanstackStartConvention
	case "config":
		return nodeConfigConvention
	case "ember-source":
		return emberConvention
	case "egg":
		return eggConvention
	case "thinkjs":
		return thinkConvention
	case "@analogjs/platform":
		return analogConvention
	case "expo-router":
		return expoRouterConvention
	case "@docusaurus/core":
		return docusaurusConvention
	case "vitest":
		return vitestConvention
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

// inNextSite is whether a file has a name that Next.js loads, at the root of a site without a manifest of its own. Next
// runs on the folder it is given, and only the configuration has to be there.
func inNextSite(file string, inventory map[string]bool) bool {
	site := nodepath.Posix.Dirname(file)
	if nodepath.Posix.Basename(site) == "src" {
		site = nodepath.Posix.Dirname(site)
	}
	name := strings.TrimPrefix(file, site+"/")
	return nextConvention.Test(name) && slices.ContainsFunc([]string{"js", "mjs", "cjs", "ts", "mts"}, func(extension string) bool {
		return inventory[nodepath.Posix.Join(site, "next.config."+extension)]
	})
}

// Prisma 8 may wrap the ORM configuration in definePrismaConfig({orm: ...}).
// Follow just the exported configuration, never an unrelated contract field.
func prismaContractPath(source *ast.SourceFile) string {
	call := defaultConfigValue(source)
	if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || len(tsx.Arguments(call)) != 1 {
		return ""
	}
	if wrapper := nodeImport(source, "prisma/config", "definePrismaConfig", false); wrapper != nil && wrapper.Text() == call.Expression().Text() {
		call = configFields(outerExpression(tsx.Arguments(call)[0]))["orm"]
	}
	if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || len(tsx.Arguments(call)) != 1 {
		return ""
	}
	for _, provider := range []string{"postgres", "sqlite", "mysql", "mariadb", "mongo"} {
		factory := nodeImport(source, "@prisma/orm-"+provider+"/config", "defineConfig", false)
		if factory == nil || factory.Text() != call.Expression().Text() {
			continue
		}
		contract := configFields(outerExpression(tsx.Arguments(call)[0]))["contract"]
		if contract != nil && ast.IsObjectLiteralExpression(contract) {
			contract = configFields(contract)["path"]
		}
		if contract != nil && ast.IsStringLiteralLike(contract) && sourcePath.Test(contract.Text()) {
			return contract.Text()
		}
	}
	return ""
}

// Only narrow React Router's app directory when every configured page is
// traceable. Computed route tables and nested route builders stay conservative.
func reactRouterPages(source *ast.SourceFile) ([]string, bool) {
	list := defaultConfigValue(source)
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil, false
	}
	index := nodeImport(source, "@react-router/dev/routes", "index", false)
	route := nodeImport(source, "@react-router/dev/routes", "route", false)
	var pages []string
	for _, call := range list.Elements() {
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) {
			return nil, false
		}
		name, args := call.Expression().Text(), tsx.Arguments(call)
		if !(index != nil && name == index.Text() && len(args) == 1 ||
			route != nil && name == route.Text() && len(args) == 2) {
			return nil, false
		}
		page := args[len(args)-1]
		if !ast.IsStringLiteralLike(page) || !sourcePath.Test(page.Text()) || strings.Contains(page.Text(), "../") {
			return nil, false
		}
		pages = append(pages, page.Text())
	}
	return pages, len(pages) != 0
}
