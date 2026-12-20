// Port of lib/performance/frontend/seo/nuxt-route-ssr.ts.
package frontendseo

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var staticRouteSegment = jsre.MustCompile(`^[\p{L}\p{N}_.-]+$`, "u")

// [id], [[id]] or [...slug]: a parameter, which route rules match through their * and ** patterns.
var dynamicRouteSegment = jsre.MustCompile(`^\[\[?(?:\.\.\.)?[\p{L}\p{N}_-]+\]\]?$`, "u")

func isRouteSegment(segment string) bool {
	if dynamicRouteSegment.Test(segment) {
		return true
	}
	return segment != "." && segment != ".." && staticRouteSegment.Test(segment)
}

var vuePageExtension = jsre.MustCompile(`\.vue$`, "i")

func couldContainChildPages(fileSystem vfs.FS, directory string, visited map[string]bool) bool {
	realDirectory := fileSystem.Realpath(directory)
	if visited[realDirectory] {
		return false
	}
	visited[realDirectory] = true
	// GetAccessibleEntries follows symlinks and omits broken links, which cannot serve a child page.
	entries := fileSystem.GetAccessibleEntries(realDirectory)
	for _, name := range entries.Files {
		if !strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "-") && vuePageExtension.Test(name) {
			return true
		}
	}
	for _, name := range entries.Directories {
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "-") {
			continue
		}
		if couldContainChildPages(fileSystem, tspath.CombinePaths(realDirectory, name), visited) {
			return true
		}
	}
	return false
}

var routeComponentSuffix = jsre.MustCompile(`\.(?:client|server)$`, "")

func leafPageRoute(fileSystem vfs.FS, pagesDirectory string, segments []string, sourceFile *ast.SourceFile, typeChecker *checker.Checker) string {
	// A route parent can render on child pages. The index file itself fills the default child route.
	if len(segments) == 0 {
		return ""
	}
	leaf := segments[len(segments)-1]
	if leaf != "index" && couldContainChildPages(fileSystem, tspath.ResolvePath(pagesDirectory, segments...), make(map[string]bool)) {
		return ""
	}
	if leaf == "" || routeComponentSuffix.Test(leaf) || !isRouteSegment(leaf) {
		return ""
	}
	for _, folder := range segments[:len(segments)-1] {
		if !routeGroupSegment.Test(folder) && !isRouteSegment(folder) {
			return ""
		}
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		call := tsx.Unreparse(statement.Expression())
		if !ast.IsCallExpression(call) || !isNuxtGlobal(tsx.Unreparse(call.Expression()), typeChecker, "definePageMeta") {
			continue
		}
		arguments := tsx.Arguments(call)
		if len(arguments) == 0 {
			return ""
		}
		options := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
		if options == nil || !ast.IsObjectLiteralExpression(options) {
			return ""
		}
		for _, key := range []string{"alias", "path"} {
			if property, unknown := effectiveConfigProperty(options, key); property != nil || unknown {
				return ""
			}
		}
	}
	return pageRoutePath(segments)
}

func inlineRouteDisablesSsr(sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	disabled := false
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		call := tsx.Unreparse(statement.Expression())
		if !ast.IsCallExpression(call) || !isNuxtGlobal(tsx.Unreparse(call.Expression()), typeChecker, "defineRouteRules") {
			continue
		}
		arguments := tsx.Arguments(call)
		if len(arguments) == 0 {
			return false
		}
		options := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
		if options == nil || !ast.IsObjectLiteralExpression(options) {
			return false
		}
		ssr, unknown := effectiveConfigProperty(options, "ssr")
		if unknown {
			return false
		}
		if ssr == nil {
			continue
		}
		if !ast.IsPropertyAssignment(ssr) {
			return false
		}
		disabled = sharedmisc.UnwrapExpression(tsx.Unreparse(ssr.Initializer())).Kind == ast.KindFalseKeyword
	}
	return disabled
}

func configMayOverrideRouteRendering(config *ast.Node) bool {
	for _, key := range []string{"extends", "extensions", "hooks", "nitro", "router"} {
		if property, unknown := effectiveConfigProperty(config, key); property != nil || unknown {
			return true
		}
	}
	for _, property := range config.Properties() {
		if ast.IsSpreadAssignment(property) {
			return true
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known || (strings.HasPrefix(name, "$") && name != "$production" && name != "$env") {
			return true
		}
	}
	modules, unknown := effectiveConfigProperty(config, "modules")
	if unknown {
		return true
	}
	if modules == nil {
		return false
	}
	if !ast.IsPropertyAssignment(modules) {
		return true
	}
	list := sharedmisc.UnwrapExpression(tsx.Unreparse(modules.Initializer()))
	return list == nil || !ast.IsArrayLiteralExpression(list) || len(list.Elements()) > 0
}

func routeDisablesServerRendering(context *rule.Context, configFile, route string, sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	if configFile == "" {
		return false
	}
	decision := nuxtConfigValue(context, configFile, func(config *ast.Node, configSourceFile *ast.SourceFile) ssrSetting {
		if configMayOverrideRouteRendering(config) {
			return ssrEnabled
		}
		envName, unknown := propertyExpression(config, "envName", configSourceFile)
		if unknown {
			return ssrEnabled
		}
		layers := routeRuleLayers(config, envName, configSourceFile)
		setting := routeRuleSsrSetting(layers, route, configSourceFile)
		if setting != ssrUnspecified {
			return setting
		}
		inlineRules, unknown := envOverrideExpression(config, []string{"experimental", "inlineRouteRules"}, configSourceFile)
		if !unknown && inlineRules != nil && inlineRules.Kind == ast.KindTrueKeyword {
			return ssrInline
		}
		return ssrEnabled
	})
	// The config reader temporarily uses bundled syntax. The page may belong to the native compiler.
	if decision == ssrInline {
		return inlineRouteDisablesSsr(sourceFile, typeChecker)
	}
	return decision == ssrDisabled
}
