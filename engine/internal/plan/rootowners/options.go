package rootowners

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// option is `options[name]`, with tsconfig.Undefined for a missing property.
func option(options *tsconfig.Object, name string) any {
	if value, ok := options.Get(name); ok {
		return value
	}
	return tsconfig.Undefined
}

func isNullish(value any) bool { return value == nil || value == tsconfig.Undefined }

// truthy is JavaScript truthiness of an option value.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	case string:
		return typed != ""
	}
	return value != tsconfig.Undefined
}

// strictEqual is `===` for option values: primitives by value, objects by identity.
func strictEqual(left, right any) bool {
	switch typed := left.(type) {
	case *tsconfig.Object:
		other, ok := right.(*tsconfig.Object)
		return ok && typed == other
	case []any:
		return false
	}
	switch right.(type) {
	case *tsconfig.Object, []any:
		return false
	}
	return left == right
}

func stringList(value any) []string {
	list, _ := value.([]any)
	strings := make([]string, 0, len(list))
	for _, element := range list {
		if text, ok := element.(string); ok {
			strings = append(strings, text)
		}
	}
	return strings
}

func numberOption(options *tsconfig.Object, name string) (float64, bool) {
	number, ok := option(options, name).(float64)
	return number, ok
}

// TypeScript 6's computed module options (getEmitScriptTarget, getEmitModuleKind, getEmitModuleResolutionKind and
// getResolveJsonModule), which differ from tsgo's: TypeScript 6 still resolves `classic` and `node10`.
const (
	targetES2015 = 2
	targetES2020 = 7
	targetES2022 = 9
	targetESNext = 99
	// targetLatestStandard is the default target.
	targetLatestStandard = 12

	moduleCommonJS = 1
	moduleES2015   = 5
	moduleES2020   = 6
	moduleES2022   = 7
	moduleESNext   = 99
	moduleNode16   = 100
	moduleNode20   = 102
	moduleNodeNext = 199

	resolutionClassic  = 1
	resolutionNode10   = 2
	resolutionNode16   = 3
	resolutionNodeNext = 99
	resolutionBundler  = 100
)

func emitModuleKind(options *tsconfig.Object) float64 {
	if module, ok := numberOption(options, "module"); ok {
		return module
	}
	target, ok := numberOption(options, "target")
	if !ok || target == 0 {
		target = targetLatestStandard
	}
	switch {
	case target == targetESNext:
		return moduleESNext
	case target >= targetES2022:
		return moduleES2022
	case target >= targetES2020:
		return moduleES2020
	case target >= targetES2015:
		return moduleES2015
	}
	return moduleCommonJS
}

func emitModuleResolution(options *tsconfig.Object) float64 {
	if resolution, ok := numberOption(options, "moduleResolution"); ok {
		return resolution
	}
	switch module := emitModuleKind(options); {
	case module == 0 || module == 2 || module == 3 || module == 4:
		return resolutionClassic
	case module == moduleNodeNext:
		return resolutionNodeNext
	case moduleNode16 <= module && module < moduleNodeNext:
		return resolutionNode16
	}
	return resolutionBundler
}

func resolveJSONModule(options *tsconfig.Object) bool {
	if value := option(options, "resolveJsonModule"); value != tsconfig.Undefined {
		return truthy(value)
	}
	if module := emitModuleKind(options); module == moduleNode20 || module == moduleNodeNext {
		return true
	}
	return emitModuleResolution(options) == resolutionBundler
}

func tristate(value any) core.Tristate {
	switch {
	case value == tsconfig.Undefined || value == nil:
		return core.TSUnknown
	case truthy(value):
		return core.TSTrue
	}
	return core.TSFalse
}

func flag(options *tsconfig.Object, name string) core.Tristate {
	if truthy(option(options, name)) {
		return core.TSTrue
	}
	return core.TSUnknown
}

// compilerOptions converts the resolution-relevant TypeScript 6 options to tsgo's, without paths: root-owners.go
// applies `paths` and `baseUrl` itself. node10 and classic resolve as bundler without package.json exports and
// imports, the closest tsgo has to their feature-less lookup.
func compilerOptions(options *tsconfig.Object) *core.CompilerOptions {
	converted := &core.CompilerOptions{
		NoDtsResolution:                 flag(options, "noDtsResolution"),
		PreserveSymlinks:                flag(options, "preserveSymlinks"),
		AllowImportingTsExtensions:      flag(options, "allowImportingTsExtensions"),
		RewriteRelativeImportExtensions: flag(options, "rewriteRelativeImportExtensions"),
		AllowArbitraryExtensions:        flag(options, "allowArbitraryExtensions"),
		ResolveJsonModule:               core.TSFalse,
		ResolvePackageJsonExports:       tristate(option(options, "resolvePackageJsonExports")),
		ResolvePackageJsonImports:       tristate(option(options, "resolvePackageJsonImports")),
	}
	if resolveJSONModule(options) {
		converted.ResolveJsonModule = core.TSTrue
	}
	if module, ok := numberOption(options, "module"); ok {
		converted.Module = core.ModuleKind(module)
	}
	if path, ok := option(options, "configFilePath").(string); ok {
		converted.ConfigFilePath = path
	}
	if value := option(options, "customConditions"); !isNullish(value) {
		converted.CustomConditions = stringList(value)
	}
	if value := option(options, "moduleSuffixes"); !isNullish(value) {
		converted.ModuleSuffixes = stringList(value)
	}
	if value := option(options, "typeRoots"); truthy(value) {
		converted.TypeRoots = stringList(value)
	}
	switch kind := emitModuleResolution(options); kind {
	case resolutionNode16, resolutionNodeNext, resolutionBundler:
		converted.ModuleResolution = core.ModuleResolutionKind(kind)
	default:
		converted.ModuleResolution = core.ModuleResolutionKindBundler
		converted.ResolvePackageJsonExports = core.TSFalse
		converted.ResolvePackageJsonImports = core.TSFalse
	}
	return converted
}

// pathMappings is options.paths as tsgo's ordered map, keys in JavaScript property order.
func pathMappings(options *tsconfig.Object) *collections.OrderedMap[string, []string] {
	paths, ok := option(options, "paths").(*tsconfig.Object)
	if !ok {
		return nil
	}
	mappings := collections.NewOrderedMapWithSizeHint[string, []string](paths.Len())
	for _, key := range paths.Keys() {
		value, _ := paths.Get(key)
		mappings.Set(key, stringList(value))
	}
	return mappings
}
