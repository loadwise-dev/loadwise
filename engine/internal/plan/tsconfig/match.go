package tsconfig

import (
	"slices"
	"strings"

	"github.com/dlclark/regexp2"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

type wildcardUsage int

const (
	usageFiles wildcardUsage = iota
	usageDirectories
	usageExclude
)

const implicitExcludePathPattern = `(?!(?:node_modules|bower_components|jspm_packages)(?:/|$))`

// wildcardMatcher holds TypeScript's regular expression fragments for one usage of a wildcard spec.
type wildcardMatcher struct {
	singleAsterisk string
	doubleAsterisk string
}

var wildcardMatchers = [...]wildcardMatcher{
	usageFiles: {
		singleAsterisk: `(?:[^./]|(?:\.(?!min\.js$))?)*`,
		doubleAsterisk: `(?:/` + implicitExcludePathPattern + `[^/.][^/]*)*?`,
	},
	usageDirectories: {
		singleAsterisk: `[^/]*`,
		doubleAsterisk: `(?:/` + implicitExcludePathPattern + `[^/.][^/]*)*?`,
	},
	usageExclude: {
		singleAsterisk: `[^/]*`,
		doubleAsterisk: `(?:/.+?)?`,
	},
}

// subPatternFromSpec is getSubPatternFromSpec. ok is false for a files or directories spec ending in `**`.
func subPatternFromSpec(spec, basePath string, usage wildcardUsage) (string, bool) {
	matcher := wildcardMatchers[usage]
	components := tspath.GetNormalizedPathComponents(spec, basePath)
	lastComponent := components[len(components)-1]
	if usage != usageExclude && lastComponent == "**" {
		return "", false
	}
	components[0] = tspath.RemoveTrailingDirectorySeparator(components[0])
	if isImplicitGlob(lastComponent) {
		components = append(components, "**", "*")
	}
	var pattern strings.Builder
	optionalCount := 0
	hasWrittenComponent := false
	for _, component := range components {
		if component == "**" {
			pattern.WriteString(matcher.doubleAsterisk)
			hasWrittenComponent = true
			continue
		}
		if usage == usageDirectories {
			pattern.WriteString("(?:")
			optionalCount++
		}
		if hasWrittenComponent {
			pattern.WriteByte('/')
		}
		if usage != usageExclude {
			var componentPattern strings.Builder
			changed := false
			switch {
			case strings.HasPrefix(component, "*"):
				componentPattern.WriteString("(?:[^./]" + matcher.singleAsterisk + ")?")
				component = component[1:]
				changed = true
			case strings.HasPrefix(component, "?"):
				componentPattern.WriteString("[^./]")
				component = component[1:]
				changed = true
			}
			if writeWildcardComponent(&componentPattern, component, matcher.singleAsterisk) {
				changed = true
			}
			if changed {
				pattern.WriteString(implicitExcludePathPattern)
			}
			pattern.WriteString(componentPattern.String())
		} else {
			writeWildcardComponent(&pattern, component, matcher.singleAsterisk)
		}
		hasWrittenComponent = true
	}
	for ; optionalCount > 0; optionalCount-- {
		pattern.WriteString(")?")
	}
	return pattern.String(), true
}

// writeWildcardComponent writes component with TypeScript's reservedCharacterPattern replacements and reports
// whether any character was replaced.
func writeWildcardComponent(pattern *strings.Builder, component, singleAsterisk string) bool {
	replaced := false
	var buffer [shortSegmentUnits]rune
	for _, char := range wildcardUnits(buffer[:0], component) {
		if char < 0x80 && (char == '_' || char == '/' || char >= '0' && char <= '9' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z') || isJSSpace(char) {
			pattern.WriteRune(char)
			continue
		}
		replaced = true
		switch {
		case char == '*':
			pattern.WriteString(singleAsterisk)
		case char == '?':
			pattern.WriteString("[^/]")
		case char < 0x80:
			pattern.WriteByte('\\')
			pattern.WriteRune(char)
		default:
			pattern.WriteRune(char)
		}
	}
	return replaced
}

func isJSSpace(char rune) bool {
	switch char {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return char >= 0x2000 && char <= 0x200a
}

func isImplicitGlob(lastPathComponent string) bool {
	return !strings.ContainsAny(lastPathComponent, ".*?")
}

// regularExpressionsForWildcards is getRegularExpressionsForWildcards.
func regularExpressionsForWildcards(specs []string, basePath string, usage wildcardUsage) []string {
	var patterns []string
	for _, spec := range specs {
		if spec == "" {
			patterns = append(patterns, "")
			continue
		}
		if pattern, ok := subPatternFromSpec(spec, basePath, usage); ok {
			patterns = append(patterns, pattern)
		}
	}
	return patterns
}

// regularExpressionForWildcard is getRegularExpressionForWildcard; it returns "" when no spec gives a pattern.
func regularExpressionForWildcard(specs []string, basePath string, usage wildcardUsage) string {
	patterns := regularExpressionsForWildcards(specs, basePath, usage)
	if len(patterns) == 0 {
		return ""
	}
	terminator := "$"
	if usage == usageExclude {
		terminator = "(?:$|/)"
	}
	var pattern strings.Builder
	pattern.WriteString("^(?:")
	for index, sub := range patterns {
		if index > 0 {
			pattern.WriteByte('|')
		}
		pattern.WriteString("(?:" + sub + ")")
	}
	pattern.WriteString(")" + terminator)
	return pattern.String()
}

func compilePattern(pattern string, caseSensitive bool) *regexp2.Regexp {
	options := regexp2.RegexOptions(regexp2.ECMAScript)
	if !caseSensitive {
		options |= regexp2.IgnoreCase
	}
	return regexp2.MustCompile(pattern, options)
}

func matches(expression *regexp2.Regexp, text string) bool {
	matched, err := expression.MatchRunes(wildcardUnits(make([]rune, 0, len(text)), text))
	return err == nil && matched
}

// directoryWalker lists directories for a config read: links are classified by the entry they point at, and the real
// path of a regular child directory comes from its parent.
type directoryWalker struct {
	host     Host
	resolved map[string]string
}

func (walker *directoryWalker) entries(directory string) (files, directories []string, err error) {
	children, err := walker.host.ReadDir(directory)
	if err != nil {
		return nil, nil, err
	}
	parent, hasParent := walker.resolved[directory]
	prefix := directory
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	for _, child := range children {
		switch child.Kind {
		case EntryLink:
			target := prefix + child.Name
			if walker.host.FileExists(target) {
				files = append(files, child.Name)
			} else if walker.host.DirectoryExists(target) {
				directories = append(directories, child.Name)
			}
		case EntryDirectory:
			directories = append(directories, child.Name)
			if hasParent {
				walker.resolved[prefix+child.Name] = parent + "/" + child.Name
			}
		case EntryFile:
			files = append(files, child.Name)
		}
	}
	return files, directories, nil
}

func (walker *directoryWalker) realpath(directory string) string {
	if known, ok := walker.resolved[directory]; ok {
		return known
	}
	target := strings.TrimSuffix(tspath.NormalizeSlashes(walker.host.Realpath(directory)), "/")
	walker.resolved[directory] = target
	return target
}

// readDirectory is readConfigDirectory, which runs TypeScript's matchFiles over the walker's listings.
func readDirectory(host Host, root string, extensions, excludes, includes []string) []string {
	caseSensitive := host.UseCaseSensitiveFileNames()
	root = tspath.NormalizePath(root)
	currentDirectory := tspath.NormalizePath(host.CurrentDirectory())
	absoluteRoot := tspath.CombinePaths(currentDirectory, root)

	includeFiles := compileFileWildcards(includes, absoluteRoot, caseSensitive)
	includeDirectories := compileWildcards(includes, absoluteRoot, usageDirectories, caseSensitive)
	exclude := compileWildcards(excludes, absoluteRoot, usageExclude, caseSensitive)

	results := make([][]string, max(len(includeFiles), 1))
	if includeFiles != nil && len(includeFiles) == 0 {
		results = nil
	}
	// Each directory carries how far every wildcard set got through its path, so a file or child only consumes
	// its own name.
	type directoryState struct {
		exclude, directories wildcardState
		files                []wildcardState
	}
	startState := func(absolutePath string) directoryState {
		var state directoryState
		if exclude != nil {
			state.exclude = exclude.start(absolutePath)
		}
		if includeDirectories != nil {
			state.directories = includeDirectories.start(absolutePath)
		}
		for _, include := range includeFiles {
			state.files = append(state.files, include.start(absolutePath))
		}
		return state
	}
	visited := map[string]bool{}
	walker := &directoryWalker{host: host, resolved: map[string]string{}}
	var visit func(path, absolutePath string, state directoryState)
	visit = func(path, absolutePath string, state directoryState) {
		canonical := tspath.GetCanonicalFileName(walker.realpath(absolutePath), caseSensitive)
		if visited[canonical] {
			return
		}
		visited[canonical] = true
		files, directories, err := walker.entries(path)
		if err != nil {
			// An implicit exclusion such as "generated" matches descendants
			// but the wildcard walk can still enter the folder itself.
			if reporter, ok := host.(interface{ recordSourceFailure(path string, err error) }); ok && !slices.ContainsFunc(excludes, func(spec string) bool {
				excluded := tspath.GetNormalizedAbsolutePath(spec, absoluteRoot)
				return tspath.GetCanonicalFileName(excluded, caseSensitive) == tspath.GetCanonicalFileName(absolutePath, caseSensitive)
			}) {
				reporter.recordSourceFailure(path, err)
			}
			return
		}
		slices.SortFunc(files, compareUTF16)
		for _, current := range files {
			if !slices.ContainsFunc(extensions, func(extension string) bool { return strings.HasSuffix(current, extension) }) {
				continue
			}
			if exclude != nil && exclude.matchesChild(state.exclude, current, true) {
				continue
			}
			name := tspath.CombinePaths(path, current)
			if includeFiles == nil {
				results[0] = append(results[0], name)
				continue
			}
			for index, include := range includeFiles {
				if include.matchesChild(state.files[index], current, true) {
					results[index] = append(results[index], name)
					break
				}
			}
		}
		slices.SortFunc(directories, compareUTF16)
		type childDirectory struct {
			path, absolutePath string
			state              directoryState
		}
		var children []childDirectory
		for _, current := range directories {
			var child directoryState
			if includeDirectories != nil {
				child.directories = includeDirectories.step(state.directories, current, false)
				if !includeDirectories.matches(child.directories) {
					continue
				}
			}
			if exclude != nil {
				child.exclude = exclude.step(state.exclude, current, false)
				if exclude.matches(child.exclude) {
					continue
				}
			}
			for index, include := range includeFiles {
				child.files = append(child.files, include.step(state.files[index], current, false))
			}
			children = append(children, childDirectory{tspath.CombinePaths(path, current), tspath.CombinePaths(absolutePath, current), child})
		}
		if prefetcher, ok := host.(directoryPrefetcher); ok && len(children) > 1 {
			paths := make([]string, len(children))
			for index, child := range children {
				paths[index] = child.path
			}
			prefetcher.PrefetchDirectories(paths)
		}
		for _, child := range children {
			visit(child.path, child.absolutePath, child.state)
		}
	}
	for _, basePath := range basePaths(root, includes, caseSensitive) {
		absolutePath := tspath.CombinePaths(currentDirectory, basePath)
		visit(basePath, absolutePath, startState(absolutePath))
	}
	var flattened []string
	for _, group := range results {
		flattened = append(flattened, group...)
	}
	return flattened
}

// pathSegments splits an absolute path at its separators; a root keeps one segment, "C:" or "".
func pathSegments(path string) []string {
	return strings.Split(strings.TrimSuffix(path, "/"), "/")
}

// basePaths is getBasePaths: the root and each include's base directory outside the ones before it.
func basePaths(root string, includes []string, caseSensitive bool) []string {
	result := []string{root}
	if includes == nil {
		return result
	}
	includeBasePaths := make([]string, 0, len(includes))
	for _, include := range includes {
		absolute := include
		if !tspath.IsRootedDiskPath(include) {
			absolute = tspath.NormalizePath(tspath.CombinePaths(root, include))
		}
		includeBasePaths = append(includeBasePaths, includeBasePath(absolute))
	}
	if caseSensitive {
		slices.SortStableFunc(includeBasePaths, compareUTF16)
	} else {
		slices.SortStableFunc(includeBasePaths, func(left, right string) int {
			if left == right {
				return 0
			}
			return compareUTF16(strings.ToUpper(left), strings.ToUpper(right))
		})
	}
	options := tspath.ComparePathsOptions{UseCaseSensitiveFileNames: caseSensitive, CurrentDirectory: root}
	for _, candidate := range includeBasePaths {
		contained := false
		for _, existing := range result {
			if tspath.ContainsPath(existing, candidate, options) {
				contained = true
				break
			}
		}
		if !contained {
			result = append(result, candidate)
		}
	}
	return result
}

// includeBasePath is getIncludeBasePath.
func includeBasePath(absolute string) string {
	absolute = tspath.NormalizeSlashes(absolute)
	wildcard := strings.IndexAny(absolute, "*?")
	if wildcard < 0 {
		if !tspath.HasExtension(absolute) {
			return absolute
		}
		return tspath.RemoveTrailingDirectorySeparator(tspath.GetDirectoryPath(absolute))
	}
	return absolute[:max(0, strings.LastIndexByte(absolute[:wildcard], '/'))]
}
