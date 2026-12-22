package tsconfig

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

var (
	supportedTSExtensions  = [][]string{{".ts", ".tsx", ".d.ts"}, {".cts", ".d.cts"}, {".mts", ".d.mts"}}
	allSupportedExtensions = [][]string{{".ts", ".tsx", ".d.ts", ".js", ".jsx"}, {".cts", ".d.cts", ".cjs"}, {".mts", ".d.mts", ".mjs"}}
)

// supportedExtensions is getSupportedExtensions.
func supportedExtensions(options *Object, extraFileExtensions []FileExtension) [][]string {
	needJSExtensions := allowJS(options)
	builtins := supportedTSExtensions
	if needJSExtensions {
		builtins = allSupportedExtensions
	}
	if len(extraFileExtensions) == 0 {
		return builtins
	}
	flatBuiltins := slices.Concat(builtins...)
	extensions := slices.Clone(builtins)
	for _, extra := range extraFileExtensions {
		isJSLike := extra.ScriptKind == 1 || extra.ScriptKind == 2
		if extra.ScriptKind == deferredScriptKind || needJSExtensions && isJSLike && !slices.Contains(flatBuiltins, extra.Extension) {
			extensions = append(extensions, []string{extra.Extension})
		}
	}
	return extensions
}

// withJSONExtension is getSupportedExtensionsWithJsonIfResolveJsonModule.
func withJSONExtension(options *Object, extensions [][]string) [][]string {
	if !resolveJSONModule(options) {
		return extensions
	}
	return append(slices.Clone(extensions), []string{".json"})
}

// fileNames is getFileNamesFromConfigSpecs: literal files first, then wildcard matches with one file per
// extension group, then JSON files an include names explicitly.
func (parse *parser) fileNames(specs configFileSpecs, basePath string, options *Object, extraFileExtensions []FileExtension) []string {
	basePath = tspath.NormalizePath(basePath)
	keyOf := func(file string) string { return tspath.GetCanonicalFileName(file, parse.caseSensitive) }
	found := foundFiles{literal: newOrderedSet(), wildcard: newOrderedSet(), wildcardJSON: newOrderedSet(), keyOf: keyOf}
	extensions := supportedExtensions(options, extraFileExtensions)
	extensionsWithJSON := withJSONExtension(options, extensions)
	for _, fileName := range specs.validatedFiles {
		file := tspath.GetNormalizedAbsolutePath(fileName, basePath)
		found.literal.set(keyOf(file), file)
	}
	if len(specs.validatedIncludes) > 0 {
		var jsonIncludes []*wildcardSet
		jsonIncludesCompiled := false
		for _, file := range readDirectory(parse.host, basePath, slices.Concat(extensionsWithJSON...), specs.validatedExcludes, specs.validatedIncludes) {
			if !tspath.FileExtensionIs(file, ".json") {
				found.addWildcard(file, extensions)
				continue
			}
			if !jsonIncludesCompiled {
				jsonIncludesCompiled = true
				jsonIncludes = jsonWildcards(specs.validatedIncludes, basePath, parse.caseSensitive)
			}
			if slices.ContainsFunc(jsonIncludes, func(include *wildcardSet) bool { return include.matchPath(file) }) {
				found.addWildcardJSON(file)
			}
		}
	}
	result := make([]string, 0, found.literal.len()+found.wildcard.len()+found.wildcardJSON.len())
	result = found.literal.appendValues(result)
	result = found.wildcard.appendValues(result)
	return found.wildcardJSON.appendValues(result)
}

// foundFiles are the files a config selects, apart by how it named them.
type foundFiles struct {
	literal, wildcard, wildcardJSON *orderedSet
	keyOf                           func(string) string
}

// addWildcard keeps one file per extension group, the one with the highest priority.
func (found foundFiles) addWildcard(file string, extensions [][]string) {
	changedKey := changedExtensionKey(file, found.keyOf)
	if hasFileWithHigherPriorityExtension(file, found.literal, found.wildcard, extensions, changedKey) {
		return
	}
	removeWildcardFilesWithLowerPriorityExtension(file, found.wildcard, extensions, changedKey)
	key := found.keyOf(file)
	if !found.literal.has(key) && !found.wildcard.has(key) {
		found.wildcard.set(key, file)
	}
}

func (found foundFiles) addWildcardJSON(file string) {
	key := found.keyOf(file)
	if !found.literal.has(key) && !found.wildcardJSON.has(key) {
		found.wildcardJSON.set(key, file)
	}
}

// jsonWildcards compiles the includes that name JSON files explicitly.
func jsonWildcards(includes []string, basePath string, caseSensitive bool) []*wildcardSet {
	var named []string
	for _, include := range includes {
		if strings.HasSuffix(include, ".json") {
			named = append(named, include)
		}
	}
	return compileFileWildcards(named, basePath, caseSensitive)
}

func extensionGroupOf(file string, extensions [][]string) []string {
	for _, group := range extensions {
		if tspath.FileExtensionIsOneOf(file, group) {
			return group
		}
	}
	return nil
}

// changedExtensionKey returns the canonical name of changeExtension(file, extension). The canonical name of the
// file without its extension is computed once: lowering never joins characters across the dot of an extension.
func changedExtensionKey(file string, keyOf func(string) string) func(extension string) string {
	base := tspath.ChangeExtension(file, "")
	if base == file {
		key := keyOf(file)
		return func(string) string { return key }
	}
	baseKey := keyOf(base)
	return func(extension string) string { return baseKey + extension }
}

func hasFileWithHigherPriorityExtension(file string, literalFiles, wildcardFiles *orderedSet, extensions [][]string, changedKey func(string) string) bool {
	group := extensionGroupOf(file, extensions)
	for _, extension := range group {
		if tspath.FileExtensionIs(file, extension) && (extension != ".ts" || !tspath.FileExtensionIs(file, ".d.ts")) {
			return false
		}
		higherPriorityPath := changedKey(extension)
		if literalFiles.has(higherPriorityPath) || wildcardFiles.has(higherPriorityPath) {
			if extension == ".d.ts" && (tspath.FileExtensionIs(file, ".js") || tspath.FileExtensionIs(file, ".jsx")) {
				continue
			}
			return true
		}
	}
	return false
}

func removeWildcardFilesWithLowerPriorityExtension(file string, wildcardFiles *orderedSet, extensions [][]string, changedKey func(string) string) {
	group := extensionGroupOf(file, extensions)
	for index := len(group) - 1; index >= 0; index-- {
		extension := group[index]
		if tspath.FileExtensionIs(file, extension) {
			return
		}
		wildcardFiles.delete(changedKey(extension))
	}
}

// orderedSet is a JavaScript Map from canonical file names to file names.
type orderedSet struct {
	keys   []string
	values map[string]string
	index  map[string]int
}

func newOrderedSet() *orderedSet {
	return &orderedSet{values: map[string]string{}, index: map[string]int{}}
}

func (set *orderedSet) has(key string) bool {
	_, ok := set.values[key]
	return ok
}

func (set *orderedSet) set(key, value string) {
	if _, ok := set.values[key]; !ok {
		set.index[key] = len(set.keys)
		set.keys = append(set.keys, key)
	}
	set.values[key] = value
}

func (set *orderedSet) delete(key string) {
	position, ok := set.index[key]
	if !ok {
		return
	}
	delete(set.values, key)
	delete(set.index, key)
	set.keys[position] = ""
}

func (set *orderedSet) len() int {
	return len(set.values)
}

func (set *orderedSet) appendValues(result []string) []string {
	for _, key := range set.keys {
		if value, ok := set.values[key]; ok {
			result = append(result, value)
		}
	}
	return result
}
