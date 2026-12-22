// Port of lib/performance/frontend/seo/nuxt-sitewide-noindex.ts.
package frontendseo

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const nuxtSitewideNoindexRuleID = "nuxt-sitewide-noindex"

var configFilePattern = jsre.MustCompile(`^nuxt\.config\.[cm]?[jt]s$`, "i")

const allRoutes = "/**"
const nuxtSitewideNoindexContextualReason = "Intentional for private, internal or staging-only apps; confirm this config ships to the public production site."
const nuxtSitewideNoindexMessage = "This Nuxt config marks every route noindex with no environment condition, so search engines drop the whole production site. Set it only outside production (for example from an environment variable), or only on the routes that must stay out of search."

// Only a missing key, not an unknown value, can fall through to another environment.
func configValue(root *ast.Node, keys ...string) (value *ast.Node, unknown bool) {
	value = root
	for _, key := range keys {
		if value == nil {
			return nil, false
		}
		if !ast.IsObjectLiteralExpression(value) {
			return nil, true
		}
		property, unknown := coresyntaxast.EffectiveProperty(value, key, nil, 0)
		if property == nil {
			return nil, unknown
		}
		if !ast.IsPropertyAssignment(property) {
			return nil, true
		}
		value = sharedmisc.UnwrapExpression(property.Initializer())
	}
	return value, false
}

// defineNuxtConfig({ ... }) or a plain export default { ... }.
func configObject(sourceFile *ast.SourceFile) *ast.Node {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsExportAssignment(statement) && !statement.AsExportAssignment().IsExportEquals {
			return unwrapConfigExpression(statement.Expression())
		}
	}
	return nil
}

func robotsMetaTags(meta *ast.Node) []*ast.Node {
	if meta == nil || !ast.IsArrayLiteralExpression(meta) {
		return nil
	}
	var tags []*ast.Node
	for _, element := range meta.Elements() {
		if content, ok := robotsTagContent(element); ok && hasNoindexDirective(content) {
			tags = append(tags, element)
		}
	}
	return tags
}

func robotsTagContent(element *ast.Node) (string, bool) {
	tag := sharedmisc.UnwrapExpression(element)
	nameValue, _ := configValue(tag, "name")
	contentValue, _ := configValue(tag, "content")
	name, _ := astkit.StringLiteralText(nameValue)
	switch jskit.ToLowerCase(name) {
	case "robots", "googlebot":
		return astkit.StringLiteralText(contentValue)
	}
	return "", false
}

// robots: false or robots: 'noindex' on the rule for every route.
func robotsExclude(robots *ast.Node) bool {
	text, ok := astkit.StringLiteralText(robots)
	return robots.Kind == ast.KindFalseKeyword || (ok && hasNoindexDirective(text))
}

func allRoutesRobots(config *ast.Node) *ast.Node {
	robots, _ := configValue(config, "routeRules", allRoutes, "robots")
	if robots != nil && robotsExclude(robots) {
		return robots
	}
	return nil
}

func siteNotIndexable(config *ast.Node) *ast.Node {
	indexable, _ := configValue(config, "site", "indexable")
	if indexable != nil && indexable.Kind == ast.KindFalseKeyword {
		return indexable
	}
	return nil
}

func hasIndexableRobotsMeta(meta *ast.Node) bool {
	if !ast.IsArrayLiteralExpression(meta) {
		return false
	}
	for _, element := range meta.Elements() {
		if content, ok := robotsTagContent(element); ok && !hasNoindexDirective(content) {
			return true
		}
	}
	return false
}

func productionEnvironment(config *ast.Node) string {
	envName, _ := configValue(config, "envName")
	if environment, ok := astkit.StringLiteralText(envName); ok {
		return environment
	}
	return "production"
}

func overriddenInProduction(config *ast.Node, keys []string) bool {
	environment := productionEnvironment(config)
	// c12 gives $env.<name> priority over the matching $<name> configuration.
	value, unknown := configValue(config, append([]string{"$env", environment}, keys...)...)
	if value == nil && !unknown {
		value, _ = configValue(config, append([]string{"$" + environment}, keys...)...)
	}
	if value == nil {
		return false
	}
	switch keys[0] {
	case "routeRules":
		return !robotsExclude(value)
	case "site":
		return value.Kind != ast.KindFalseKeyword
	}
	return len(robotsMetaTags(value)) == 0 && hasIndexableRobotsMeta(value)
}

func listContainsRobotsModule(modules *ast.Node) bool {
	if modules == nil || !ast.IsArrayLiteralExpression(modules) {
		return false
	}
	for _, element := range modules.Elements() {
		value := sharedmisc.UnwrapExpression(element)
		if ast.IsArrayLiteralExpression(value) && len(value.Elements()) > 0 {
			value = sharedmisc.UnwrapExpression(value.Elements()[0])
		}
		if ast.IsStringLiteralLike(value) && (value.Text() == "@nuxtjs/robots" || value.Text() == "@nuxtjs/seo") {
			return true
		}
	}
	return false
}

func hasActiveRobotsModule(config *ast.Node) bool {
	modules, _ := configValue(config, "modules")
	if listContainsRobotsModule(modules) {
		return true
	}
	environment := productionEnvironment(config)
	modules, _ = configValue(config, "$env", environment, "modules")
	if listContainsRobotsModule(modules) {
		return true
	}
	modules, _ = configValue(config, "$"+environment, "modules")
	return listContainsRobotsModule(modules)
}

func CheckNuxtSitewideNoindex(sourceFile *ast.SourceFile, context *rule.Context) {
	fileName := sourceFile.FileName()
	normalized := system.NormalizeSlashes(fileName)
	if !configFilePattern.Test(tspath.GetBaseFileName(normalized)) {
		return
	}
	root, _ := packageRootOf(context.FS(), fileName)
	if root == "" || tspath.GetDirectoryPath(tspath.GetNormalizedAbsolutePath(normalized, context.Scan.CurrentDirectory)) != root {
		return
	}
	if !packageDependsOn(context.FS(), fileName, "nuxt") {
		return
	}
	config := configObject(sourceFile)
	if config == nil {
		return
	}
	// routeRules robots and site.indexable do nothing unless a robots module is installed and loaded by Nuxt.
	robotsModule := slices.ContainsFunc([]string{"@nuxtjs/robots", "@nuxtjs/seo"}, func(name string) bool {
		return packageDependsOn(context.FS(), fileName, name)
	}) && hasActiveRobotsModule(config)
	// Each finding with the key an environment override must set again to change it.
	report := func(keys []string, node *ast.Node) {
		if node != nil && !overriddenInProduction(config, keys) && !isConditional(node) {
			context.Report(node, nuxtSitewideNoindexRuleID, nuxtSitewideNoindexMessage, nuxtSitewideNoindexContextualReason, nil)
		}
	}
	metaPath := []string{"app", "head", "meta"}
	meta, _ := configValue(config, metaPath...)
	for _, tag := range robotsMetaTags(meta) {
		report(metaPath, tag)
	}
	if robotsModule {
		report([]string{"routeRules", allRoutes, "robots"}, allRoutesRobots(config))
		report([]string{"site", "indexable"}, siteNotIndexable(config))
	}
}
