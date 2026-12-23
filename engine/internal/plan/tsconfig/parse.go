// Package tsconfig parses tsconfig.json and jsconfig.json files exactly as TypeScript 6's
// getParsedCommandLineOfConfigFile does for parseProjectConfig in lib/performance/project-host.ts, with the
// directory listing of readConfigDirectory in lib/performance/probe-caches.ts and the component extensions of
// lib/shared/analysis/component-scripts.ts. Options come out as the object TypeScript builds, so JSON.stringify
// order, enum numbers, lib file names and absolute file paths match. PlannedSettings mirrors withoutEmitOptions
// (lib/performance/cli/emit-options.ts) and optionsWithFallbackJsx (lib/performance/analysis/missing-packages.ts).
package tsconfig

import (
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// FileExtension is a FileExtensionInfo TypeScript accepts as an extra source extension.
type FileExtension struct {
	Extension      string
	IsMixedContent bool
	ScriptKind     int
}

// deferredScriptKind is ScriptKind.Deferred.
const deferredScriptKind = 7

// ComponentExtensions are the componentExtensions of lib/shared/analysis/component-scripts.ts.
var ComponentExtensions = []FileExtension{
	{Extension: ".vue", IsMixedContent: true, ScriptKind: deferredScriptKind},
	{Extension: ".svelte", IsMixedContent: true, ScriptKind: deferredScriptKind},
}

// Reference is a ProjectReference. Prepend and Circular hold the raw JSON values, or Undefined.
type Reference struct {
	Path         string
	OriginalPath string
	Prepend      any
	Circular     any
}

// MarshalJSON writes the reference as JSON.stringify does.
func (reference Reference) MarshalJSON() ([]byte, error) {
	object := NewObject()
	object.Set("path", reference.Path)
	object.Set("originalPath", reference.OriginalPath)
	object.Set("prepend", reference.Prepend)
	object.Set("circular", reference.Circular)
	return object.MarshalJSON()
}

// ResolveProjectReferencePath is ts.resolveProjectReferencePath: a reference names a config file or a folder
// holding tsconfig.json.
func ResolveProjectReferencePath(reference Reference) string {
	if tspath.FileExtensionIs(reference.Path, tspath.ExtensionJson) {
		return reference.Path
	}
	return tspath.CombinePaths(reference.Path, "tsconfig.json")
}

// Parsed is the ParsedCommandLine of a config.
type Parsed struct {
	// Options are the compiler options as TypeScript builds the object.
	Options *Object
	// FileNames are the root files, in TypeScript's order and spelling.
	FileNames []string
	// ProjectReferences is nil when the config has no references array.
	ProjectReferences []Reference
	Errors            []*Diagnostic
	// Ignored are the unknown compiler options and values, which stop nothing (see tolerated.go).
	Ignored []*Diagnostic
	// Raw is the config's JSON after extends filled in its files, include and exclude.
	Raw *Object
	// excludes retains the resolved specs for sources outside the include patterns.
	excludes []string
	// ownError is set when the config itself is broken; TypeScript keeps a base's parse errors in Errors, not its own.
	ownError *Diagnostic
}

// ConfigError is the unrecoverable diagnostic of a config that cannot be read; its message is the text
// parseProjectConfig throws.
type ConfigError struct {
	Diagnostic *Diagnostic
}

func (configError *ConfigError) Error() string { return DiagnosticText(configError.Diagnostic) }

// Parse parses configFile, as given by the caller, with the component extensions Loadwise passes.
func Parse(configFile string, host Host) (*Parsed, error) {
	return ParseWithExtensions(configFile, host, ComponentExtensions)
}

// ParseAll parses configs concurrently on a host that is safe for concurrent use, such as OSHost. Each result
// is what Parse returns for that config.
func ParseAll(configFiles []string, host Host) ([]*Parsed, []error) {
	parsed := make([]*Parsed, len(configFiles))
	errs := make([]error, len(configFiles))
	next := make(chan int)
	var group sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(configFiles)) {
		group.Go(func() {
			for index := range next {
				parsed[index], errs[index] = Parse(configFiles[index], host)
			}
		})
	}
	for index := range configFiles {
		next <- index
	}
	close(next)
	group.Wait()
	return parsed, errs
}

// ParseWithExtensions parses configFile with the given extra file extensions.
func ParseWithExtensions(configFile string, host Host, extraFileExtensions []FileExtension) (*Parsed, error) {
	text, ok := host.ReadFile(configFile)
	var ownError *Diagnostic
	if !ok {
		if !host.FileExists(configFile) {
			return nil, &ConfigError{Diagnostic: newCompilerDiagnostic(diagnosticCannotReadFile, configFile)}
		}
		text, ownError = "{}", unreadableDiagnostic(configFile)
	}
	file := parseJSONText(configFile, text)
	if len(file.diagnostics) > 0 {
		ownError = file.diagnostics[0]
	}
	currentDirectory := host.CurrentDirectory()
	basePath := tspath.GetNormalizedAbsolutePath(tspath.GetDirectoryPath(configFile), currentDirectory)
	configFileName := tspath.GetNormalizedAbsolutePath(configFile, currentDirectory)
	parse := &parser{host: host, caseSensitive: host.UseCaseSensitiveFileNames()}
	parsed := parse.parseContent(file, basePath, configFileName, extraFileExtensions)
	parsed.ownError = ownError
	return parsed, nil
}

type parser struct {
	host          Host
	caseSensitive bool
	errors        []*Diagnostic
	ignored       []*Diagnostic
	bases         map[string]*parsedConfig
	cycles        int
}

// configFileSpecs are the validated files, include and exclude specs of a config.
type configFileSpecs struct {
	includeSpecs      []any
	excludeSpecs      []any
	validatedFiles    []string
	validatedIncludes []string
	validatedExcludes []string
	hasIncludes       bool
	hasExcludes       bool
}

// parseContent is parseJsonConfigFileContentWorker.
func (parse *parser) parseContent(file *sourceFile, basePath, configFileName string, extraFileExtensions []FileExtension) *Parsed {
	parsedConfig := parse.parseConfig(file, basePath, configFileName, nil)
	raw := parsedConfig.raw
	options := NewObject()
	if parsedConfig.options != nil {
		options = parsedConfig.options.Clone()
	}
	options = substituteConfigDir(options, basePath)
	options.Set("configFilePath", tspath.NormalizeSlashes(configFileName))
	basePathForFileNames := tspath.NormalizePath(tspath.GetDirectoryPath(tspath.GetNormalizedAbsolutePath(configFileName, basePath)))
	specs := parse.configFileSpecs(raw, file, options, configFileName, basePathForFileNames)
	fileNames := parse.fileNames(specs, basePathForFileNames, options, extraFileExtensions)
	if len(fileNames) == 0 && !hasProperty(raw, "files") && !hasProperty(raw, "references") {
		parse.errors = append(parse.errors, newCompilerDiagnostic(diagnosticNoInputs, configFileName, Stringify(orEmpty(specs.includeSpecs)), Stringify(orEmpty(specs.excludeSpecs))))
	}
	return &Parsed{
		Options:           options,
		FileNames:         fileNames,
		ProjectReferences: projectReferences(raw, basePathForFileNames),
		Errors:            parse.errors,
		Ignored:           parse.ignored,
		Raw:               raw,
		excludes:          specs.validatedExcludes,
	}
}

// ExclusionFilter applies the inherited excludes and output directories without
// enumerating the project a second time. The input is an absolute file name.
func (parsed *Parsed) ExclusionFilter(directory string, caseSensitive bool) func(string) bool {
	excluded := compileWildcards(parsed.excludes, tspath.NormalizeSlashes(directory), usageExclude, caseSensitive)
	return func(filename string) bool {
		return excluded != nil && excluded.matchPath(tspath.NormalizeSlashes(filename))
	}
}

func orEmpty(values []any) []any {
	if values == nil {
		return []any{}
	}
	return values
}

func hasProperty(object *Object, key string) bool {
	_, ok := object.Get(key)
	return ok
}

// rawArray is getPropFromRaw: the array a raw property holds, if any.
func rawArray(raw *Object, key string) ([]any, bool) {
	value, ok := raw.Get(key)
	if !ok {
		return nil, false
	}
	values, isArray := value.([]any)
	return values, isArray
}

func (parse *parser) configFileSpecs(raw *Object, file *sourceFile, options *Object, configFileName, basePath string) configFileSpecs {
	var specs configFileSpecs
	references, hasReferencesArray := rawArray(raw, "references")
	_, referencesPresent := raw.Get("references")
	if value, _ := raw.Get("references"); value == nil || value == Undefined {
		referencesPresent = false
	}
	filesSpecs, hasFiles := rawArray(raw, "files")
	if hasFiles {
		hasZeroOrNoReferences := !referencesPresent || hasReferencesArray && len(references) == 0
		if len(filesSpecs) == 0 && hasZeroOrNoReferences && !hasProperty(raw, "extends") {
			node := filesValueNode(file)
			parse.errors = append(parse.errors, nodeDiagnostic(file, node, diagnosticFilesListEmpty, configFileName))
		}
	}
	includeSpecs, hasIncludes := rawArray(raw, "include")
	excludeSpecs, hasExcludes := rawArray(raw, "exclude")
	if _, excludePresent := raw.Get("exclude"); !excludePresent || isNullish(raw, "exclude") {
		var derived []any
		for _, key := range []string{"outDir", "declarationDir"} {
			if value, _ := options.Get(key); jsTruthy(value) {
				derived = append(derived, value)
			}
		}
		if derived != nil {
			excludeSpecs, hasExcludes = derived, true
		}
	}
	if !hasFiles && !hasIncludes {
		includeSpecs, hasIncludes = []any{"**/*"}, true
	}
	if hasIncludes {
		specs.includeSpecs = includeSpecs
		specs.hasIncludes = true
		specs.validatedIncludes = substituteSpecs(parse.validateSpecs(includeSpecs, true, file, "include"), basePath)
	}
	if hasExcludes {
		specs.excludeSpecs = excludeSpecs
		specs.hasExcludes = true
		specs.validatedExcludes = substituteSpecs(parse.validateSpecs(excludeSpecs, false, file, "exclude"), basePath)
	}
	if hasFiles {
		var files []string
		for _, spec := range filesSpecs {
			if text, ok := spec.(string); ok {
				files = append(files, text)
			}
		}
		specs.validatedFiles = substituteSpecs(files, basePath)
	}
	return specs
}

// filesValueNode is the value node of the config's own first `files` property, if any.
func filesValueNode(file *sourceFile) *jsonNode {
	root := file.rootObject()
	if root == nil {
		return nil
	}
	for _, property := range root.properties {
		if name, ok := property.propertyName(); ok && name == "files" {
			return property.value
		}
	}
	return nil
}

// isNullish reports a property holding null or undefined, which getPropFromRaw treats as absent.
func isNullish(raw *Object, key string) bool {
	value, ok := raw.Get(key)
	return ok && (value == nil || value == Undefined)
}

// validateSpecs keeps the string specs without a wildcard error, reporting the others.
func (parse *parser) validateSpecs(specs []any, disallowTrailingRecursion bool, file *sourceFile, key string) []string {
	var valid []string
	for _, spec := range specs {
		text, ok := spec.(string)
		if !ok {
			continue
		}
		if message := specDiagnostic(text, disallowTrailingRecursion); message != nil {
			parse.errors = append(parse.errors, nodeDiagnostic(file, specNode(file, key, text), message, text))
			continue
		}
		valid = append(valid, text)
	}
	if valid == nil {
		valid = []string{}
	}
	return valid
}

// specNode is getTsConfigPropArrayElementValue: the string element of the config's own key array equal to spec.
func specNode(file *sourceFile, key, spec string) *jsonNode {
	root := file.rootObject()
	if root == nil {
		return nil
	}
	for _, property := range root.properties {
		if name, ok := property.propertyName(); !ok || name != key || property.value == nil || property.value.kind != kindArray {
			continue
		}
		for _, element := range property.value.elements {
			if element.kind == kindString && element.text == spec {
				return element
			}
		}
	}
	return nil
}

// specDiagnostic is specToDiagnostic.
func specDiagnostic(spec string, disallowTrailingRecursion bool) *message {
	if disallowTrailingRecursion && (spec == "**" || spec == "**/" || strings.HasSuffix(spec, "/**") || strings.HasSuffix(spec, "/**/")) {
		return diagnosticTrailingRecursion
	}
	if invalidDotDotAfterRecursiveWildcard(spec) {
		return diagnosticParentAfterRecursion
	}
	return nil
}

func invalidDotDotAfterRecursiveWildcard(spec string) bool {
	wildcardIndex := strings.Index(spec, "/**/")
	if strings.HasPrefix(spec, "**/") {
		wildcardIndex = 0
	}
	if wildcardIndex == -1 {
		return false
	}
	lastDotIndex := strings.LastIndex(spec, "/../")
	if strings.HasSuffix(spec, "/..") {
		lastDotIndex = len(spec)
	}
	return lastDotIndex > wildcardIndex
}

// substituteSpecs is getSubstitutedStringArrayWithConfigDirTemplate, which keeps the list when nothing changes.
func substituteSpecs(specs []string, basePath string) []string {
	var result []string
	for index, spec := range specs {
		if !startsWithConfigDirTemplate(spec) {
			continue
		}
		if result == nil {
			result = slices.Clone(specs)
		}
		result[index] = substitutedPath(spec, basePath)
	}
	if result == nil {
		return specs
	}
	return result
}

func substitutedPath(value, basePath string) string {
	return tspath.GetNormalizedAbsolutePath(strings.Replace(value, configDirTemplate, "./", 1), basePath)
}

// substituteConfigDir is handleOptionConfigDirTemplateSubstitution for compiler options.
func substituteConfigDir(options *Object, basePath string) *Object {
	result := options
	set := func(name string, value any) {
		if result == options {
			result = options.Clone()
		}
		result.Set(name, value)
	}
	for _, option := range substitutedOptions {
		value, ok := options.Get(option.Name)
		if !ok || value == Undefined {
			continue
		}
		switch option.Type {
		case "string":
			if text, isString := value.(string); isString && startsWithConfigDirTemplate(text) {
				set(option.Name, substitutedPath(text, basePath))
			}
		case "list":
			if list, changed := substituteList(value, basePath); changed {
				set(option.Name, list)
			}
		case "object":
			if mapLike, changed := substituteMap(value, basePath); changed {
				set(option.Name, mapLike)
			}
		}
	}
	return result
}

func substituteList(value any, basePath string) ([]any, bool) {
	list, isArray := value.([]any)
	if !isArray {
		return nil, false
	}
	var result []any
	for index, element := range list {
		text, isString := element.(string)
		if !isString || !startsWithConfigDirTemplate(text) {
			continue
		}
		if result == nil {
			result = slices.Clone(list)
		}
		result[index] = substitutedPath(text, basePath)
	}
	return result, result != nil
}

// substituteMap substitutes in the lists of a map such as paths, cloning it only when one changes.
func substituteMap(value any, basePath string) (*Object, bool) {
	mapLike, isObject := value.(*Object)
	if !isObject {
		return nil, false
	}
	var substituted *Object
	for _, key := range mapLike.Keys() {
		element, _ := mapLike.Get(key)
		list, changed := substituteList(element, basePath)
		if !changed {
			continue
		}
		if substituted == nil {
			substituted = mapLike.Clone()
		}
		substituted.Set(key, list)
	}
	return substituted, substituted != nil
}

// projectReferences is getProjectReferences.
func projectReferences(raw *Object, basePath string) []Reference {
	references, ok := rawArray(raw, "references")
	if !ok {
		return nil
	}
	var result []Reference
	for _, element := range references {
		object, isObject := element.(*Object)
		if !isObject {
			continue
		}
		path, _ := object.Get("path")
		text, isString := path.(string)
		if !isString {
			continue
		}
		reference := Reference{Path: tspath.GetNormalizedAbsolutePath(text, basePath), OriginalPath: text, Prepend: Undefined, Circular: Undefined}
		if value, ok := object.Get("prepend"); ok {
			reference.Prepend = value
		}
		if value, ok := object.Get("circular"); ok {
			reference.Circular = value
		}
		result = append(result, reference)
	}
	return result
}
