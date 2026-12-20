package tsconfig

import (
	"regexp"
	"strings"
)

// emitOnlyOptions and removedOptionsWithoutEffect are the options withoutEmitOptions drops.
var (
	emitOnlyOptions = []string{
		"rootDir", "outDir", "outFile", "declaration", "declarationDir", "declarationMap", "emitDeclarationOnly",
		"isolatedDeclarations", "composite", "incremental", "tsBuildInfoFile", "sourceMap", "inlineSourceMap",
		"inlineSources", "sourceRoot", "mapRoot", "noEmitOnError",
	}
	removedOptionsWithoutEffect = []string{
		"importsNotUsedAsValues", "preserveValueImports", "suppressImplicitAnyIndexErrors",
		"suppressExcessPropertyErrors", "noStrictGenericChecks", "noImplicitUseStrict", "charset", "out",
	}
)

// jsxPreserve is ts.JsxEmit.Preserve.
const jsxPreserve = 1

// WithoutEmitOptions is withoutEmitOptions in lib/performance/cli/emit-options.ts.
func WithoutEmitOptions(options *Object) *Object {
	result := options.Clone()
	for _, name := range emitOnlyOptions {
		result.Delete(name)
	}
	for _, name := range removedOptionsWithoutEffect {
		result.Delete(name)
	}
	return result
}

var jsxRootPattern = regexp.MustCompile(`(?i)\.[jt]sx$`)

// OptionsWithFallbackJsx is optionsWithFallbackJsx in lib/performance/analysis/missing-packages.ts: a config
// whose base is not installed still parses its JSX roots.
func OptionsWithFallbackJsx(parsed *Parsed, missingBase bool) *Object {
	if !missingBase || parsed.Options.Defined("jsx") {
		return parsed.Options
	}
	for _, file := range parsed.FileNames {
		if jsxRootPattern.MatchString(file) {
			options := parsed.Options.Clone()
			options.Set("jsx", float64(jsxPreserve))
			return options
		}
	}
	return parsed.Options
}

// PlannedSettings are the settings a program job of this config carries: `{ ...withoutEmitOptions(options),
// ...analysisOptions }` over the fallback JSX options. missingBase is whether any error names an uninstalled
// base config (see MissingPackageBase).
func PlannedSettings(parsed *Parsed, missingBase bool) *Object {
	settings := WithoutEmitOptions(OptionsWithFallbackJsx(parsed, missingBase))
	settings.Set("noEmit", true)
	settings.Set("ignoreDeprecations", "6.0")
	return settings
}

// HasMissingPackageBase reports whether any of the errors names an uninstalled base config.
func HasMissingPackageBase(errors []*Diagnostic) bool {
	for _, diagnostic := range errors {
		if _, ok := MissingPackageBase(diagnostic); ok {
			return true
		}
	}
	return false
}

var (
	quotedName          = regexp.MustCompile(`'([^']+)'`)
	rootedOrRelative    = regexp.MustCompile(`(?i)^(?:\.|/|[a-z]:)`)
	generatedConfigPath = regexp.MustCompile(`(?:^|[\\/])\.(?:nuxt|svelte-kit|astro|nitro|next|output|react-router)[\\/]`)
)

// MissingPackageBase is missingPackageBase in lib/shared/workspaces.ts: the base config a TS6053 or TS5083 error
// names when it is an uninstalled package or a config a framework generates.
func MissingPackageBase(diagnostic *Diagnostic) (string, bool) {
	match := quotedName.FindStringSubmatch(strings.ReplaceAll(diagnostic.Text, "\n", " "))
	if match == nil {
		return "", false
	}
	missing := match[1]
	switch diagnostic.Code {
	case diagnosticCannotReadFile.code:
		return missing, generatedConfigPath.MatchString(missing)
	case diagnosticFileNotFound.code:
		return missing, !rootedOrRelative.MatchString(missing)
	}
	return "", false
}
