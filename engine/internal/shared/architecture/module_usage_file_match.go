// Port of lib/maintainability/unused/module-usage-file-match.ts.
// Bundler calls that load every file matching a literal pattern: Vite's `import.meta.glob(...)` and
// webpack's `require.context(...)`. The matching files are used even though no specifier names them.
package architecture

import (
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// FileMatch is hoisted into model (H-model owns it).
type FileMatch = model.FileMatch

// UnmatchedLoad is a literal call whose files this scan cannot list: everything under Directory counts as loaded by it.
type UnmatchedLoad struct {
	Directory string
	// Pattern is what was written and could not be followed, for the finding's reason.
	Pattern string
}

// FileMatchLoadResult is the TS FileMatchLoad union (FileMatch | UnmatchedLoad | 'unresolvable' | undefined):
// at most one field is set; all zero is undefined.
type FileMatchLoadResult struct {
	FileMatch    *FileMatch
	Unmatched    *UnmatchedLoad
	Unresolvable bool
}

// AliasPaths returns ok=false when the TS returns undefined: no alias applies or a target leaves the scanned project.
type AliasPaths func(specifier string) ([]string, bool)

// Position is the { line, column } object the TS passes around.
type Position struct {
	Line   int
	Column int
}

// Go's regexp is enough for relativePattern: it has only escaped dots and an anchor.
var relativePattern = regexp.MustCompile(`^\.\.?(?:/|$)`)

// `@/x`, `~/x`, `@@/x`, `~~/x` and `#name/x`: an alias names some project folder this scan cannot resolve, but what
// follows it must still end the path of every file it loads.
var aliasHead = jsre.MustCompile(`^(?:@@?|~~?|#[\w.-]+)\/(.*)$`, "")

// The pattern and the file names it runs against both come from the scanned repository. A pattern inside
// this budget has no nested groups, backreferences or lookarounds, a bounded number of groups,
// alternatives and variable terms, and meets only paths up to MAX_MATCHED_PATH_LENGTH; anything else is
// not run.
const maxPatternLength = 200
const maxGroups = 3

// Each alternative inside a group is one more branch the engine retries on failure.
const maxGroupAlternations = 8

// A quantifier whose repeat count can vary by more than one multiplies the backtracking: adjacent `.{0,30}` terms
// cost n^k. Optional `?` terms double it each. A fixed `{n}` repeat adds no choices.
const maxVariableQuantifiers = 2

// An unanchored pattern is retried from every start position of the path, so each variable term costs one
// more power of the path length on top of that.
const maxUnanchoredVariableQuantifiers = 1
const maxOptionalQuantifiers = 3

// A longer path is not run against the pattern and counts as matched, the conservative answer.
const maxMatchedPathLength = 128

// The parts of a pattern the budget cares about; escapes and character classes are matched so that what
// they contain is not mistaken for a group or a quantifier. A group's own `?:` or `?<name>` is part of its
// opening, and a `?` after a quantifier is the lazy modifier.
var budgetToken = jsre.MustCompile(
	`(?<backReference>\\(?:[1-9]|k<))|\\.|(?<classStart>\[)|(?<classEnd>\])|(?<lookaround>\(\?(?:=|!|<=|<!))|(?<open>\((?:\?(?::|<))?)|(?<close>\)[*+?{]?)|(?<alternation>\|)|(?<quantifier>[*+]|\{\d+(?:,\d*)?\}|\?)\??`,
	"gs",
)

func isImportMetaGlob(callee *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	target := tsx.Unreparse(callee.Expression())
	return callee.Name().Text() == "glob" &&
		ast.IsMetaProperty(target) &&
		target.AsMetaProperty().KeywordToken == ast.KindImportKeyword
}

func isRequireContext(callee *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	target := tsx.Unreparse(callee.Expression())
	return callee.Name().Text() == "context" &&
		ast.IsIdentifier(target) &&
		target.Text() == "require" &&
		!IsLoaderShadowed(target)
}

// literalStrings returns ok=false when the TS returns undefined; an empty list is the TS `[]`.
func literalStrings(argument *ast.Node) ([]string, bool) {
	target := ResolvedPath(skipOuter(argument))
	if ast.IsStringLiteralLike(target) {
		return []string{target.Text()}, true
	}
	if !ast.IsArrayLiteralExpression(target) {
		return nil, false
	}
	texts := []string{}
	for _, element := range target.Elements() {
		element = skipOuter(element)
		if !ast.IsStringLiteralLike(element) {
			return nil, false
		}
		texts = append(texts, element.Text())
	}
	return texts, true
}

// Vite's `base` option moves what patterns are relative to, and a spread or computed key can hide it.
func mayChangeGlobBase(property *ast.Node) bool {
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return true
	}
	name := property.Name()
	if !ast.IsIdentifier(name) && !ast.IsStringLiteral(name) {
		return true
	}
	return name.Text() == "base"
}

func unmatchedLoad(directory string, pattern string) FileMatchLoadResult {
	return FileMatchLoadResult{Unmatched: &UnmatchedLoad{Directory: directory, Pattern: pattern}}
}

type pathsMatch struct {
	prefix   string
	captured string
	targets  []string
}

// TypeScript's rule: of the `paths` keys whose `prefix*suffix` shape fits, the longest prefix wins. A bare `*`
// key is skipped: it would claim every alias a bundler defines on its own.
// Object.entries orders integer-like keys first; a `paths` key such as "1" is not modelled and keeps tsconfig order.
func longestPathsMatch(specifier string, paths *orderedPaths) *pathsMatch {
	if targets, found := paths.get(specifier); found && !strings.Contains(specifier, "*") {
		return &pathsMatch{prefix: specifier, captured: "", targets: targets}
	}
	var best *pathsMatch
	for _, entry := range paths.entries {
		pieces := strings.Split(entry.key, "*")
		if len(pieces) != 2 || pieces[0] == "" {
			continue
		}
		prefix, suffix := pieces[0], pieces[1]
		fits := jskit.Length(specifier) >= jskit.Length(entry.key)-1 && strings.HasPrefix(specifier, prefix) && strings.HasSuffix(specifier, suffix)
		if !fits || (best != nil && jskit.Length(best.prefix) >= jskit.Length(prefix)) {
			continue
		}
		best = &pathsMatch{prefix: prefix, captured: specifier[len(prefix) : len(specifier)-len(suffix)], targets: entry.targets}
	}
	return best
}

type orderedPath struct {
	key     string
	targets []string
}

// orderedPaths is the compiler options' `paths` object with its key order.
type orderedPaths struct {
	entries []orderedPath
}

func (paths *orderedPaths) get(key string) ([]string, bool) {
	for _, entry := range paths.entries {
		if entry.key == key {
			return entry.targets, true
		}
	}
	return nil, false
}

// nativeIsAbsolute is path.isAbsolute on the platform's own separators.
func nativeIsAbsolute(file string) bool {
	if runtime.GOOS != "windows" {
		return strings.HasPrefix(file, "/")
	}
	return win32IsAbsolute(file)
}

// nativeResolve is path.resolve(...parts): the last absolute part wins, the rest are joined below it, and a result
// that is still relative is taken from the working directory.
func nativeResolve(parts ...string) string {
	start := 0
	for index := len(parts) - 1; index >= 0; index-- {
		if nativeIsAbsolute(parts[index]) {
			start = index
			break
		}
	}
	resolved, err := filepath.Abs(filepath.Join(parts[start:]...))
	if err != nil {
		return filepath.Clean(filepath.Join(parts[start:]...))
	}
	return resolved
}

// TsconfigAliasPaths returns nil when the TS returns undefined. resolve.OptionsFor may be nil.
// Follows specifiers through the `paths` aliases of the file's tsconfig, such as `@modules/*.ts` to
// `src/modules/*.ts` for `"@modules/*": ["./src/modules/*"]`. Only a resolver that knows compiler options can.
func TsconfigAliasPaths(resolve model.ModuleResolver, fileAbsolute string, file string) AliasPaths {
	if resolve.OptionsFor == nil {
		return nil
	}
	options := resolve.OptionsFor(fileAbsolute)
	if options == nil || options.Paths == nil {
		return nil
	}
	// `baseUrl ?? pathsBasePath`: typescript-go leaves both empty when the TS leaves them undefined.
	base := options.BaseUrl
	if base == "" {
		base = options.PathsBasePath
	}
	if base == "" {
		return nil
	}
	paths := &orderedPaths{}
	for key, targets := range options.Paths.Entries() {
		paths.entries = append(paths.entries, orderedPath{key: key, targets: targets})
	}
	// `file` is the project-relative form of `fileAbsolute`, so stepping up once per segment reaches the root.
	steps := []string{fileAbsolute}
	for range strings.Split(file, "/") {
		steps = append(steps, "..")
	}
	root := nativeResolve(steps...)
	return func(specifier string) ([]string, bool) {
		match := longestPathsMatch(specifier, paths)
		if match == nil {
			return nil, false
		}
		for _, target := range match.targets {
			if len(strings.Split(target, "*")) > 2 {
				return nil, false
			}
		}
		mapped := []string{}
		for _, target := range match.targets {
			replaced := strings.ReplaceAll(target, "*", match.captured)
			mapped = append(mapped, system.RelativePosix(root, nativeResolve(base, replaced)))
		}
		for _, target := range mapped {
			if target == ".." || strings.HasPrefix(target, "../") || nativeIsAbsolute(target) {
				return nil, false
			}
		}
		return mapped, true
	}
}

// `./a/*.ts` beside the file, or `/a/*.ts` from the root of the package that holds it, which stays
// root-absolute here until the matcher knows the package. An alias pattern matches its tail at any depth,
// unless nothing but wildcards follows the alias. A bare pattern could point anywhere. ok=false is the TS `undefined`.
func patternGlobs(pattern string, file string, aliasPaths AliasPaths, negated bool) ([]string, bool) {
	if strings.HasPrefix(pattern, "/") {
		return []string{posixNormalize(pattern)}, true
	}
	if relativePattern.MatchString(pattern) {
		return []string{posixJoin(posixDirname(file), pattern)}, true
	}
	if aliasPaths != nil {
		if mapped, ok := aliasPaths(pattern); ok {
			return mapped, true
		}
	}
	// A widened exclusion could erase evidence of files a positive pattern actually loads.
	if negated {
		return []string{}, true
	}
	if match := aliasHead.Exec(pattern); match != nil {
		if aliasTail, defined := match.Group(1); defined && strings.IndexFunc(aliasTail, func(character rune) bool { return character != '*' && character != '/' }) >= 0 {
			return []string{"**/" + aliasTail}, true
		}
	}
	return nil, false
}

func globLoad(call *ast.Node, file string, aliasPaths AliasPaths) FileMatchLoadResult {
	arguments := []*ast.Node{}
	for _, argument := range tsx.Arguments(call) {
		arguments = append(arguments, skipOuter(argument))
	}
	var patterns, options *ast.Node
	if len(arguments) > 0 {
		patterns = arguments[0]
	}
	if len(arguments) > 1 {
		options = arguments[1]
	}
	var written []string
	ok := false
	if patterns != nil {
		written, ok = literalStrings(patterns)
	}
	if !ok {
		return FileMatchLoadResult{Unresolvable: true}
	}
	description := strings.Join(written, ", ")
	if options != nil && (!ast.IsObjectLiteralExpression(options) || anyNode(options.Properties(), mayChangeGlobBase)) {
		return unmatchedLoad(".", description)
	}
	include := []string{}
	exclude := []string{}
	for _, pattern := range written {
		negated := strings.HasPrefix(pattern, "!")
		unsigned := pattern
		if negated {
			unsigned = pattern[1:]
		}
		resolved, defined := patternGlobs(unsigned, file, aliasPaths, negated)
		if !defined {
			return unmatchedLoad(".", description)
		}
		if negated {
			exclude = append(exclude, resolved...)
		} else {
			include = append(include, resolved...)
		}
	}
	if len(include) > 0 {
		return FileMatchLoadResult{FileMatch: &FileMatch{Kind: model.FileMatchKindGlob, Include: include, Exclude: exclude}}
	}
	return FileMatchLoadResult{Unresolvable: true}
}

type quantifierKindName string

const (
	quantifierVariable quantifierKindName = "variable"
	quantifierOptional quantifierKindName = "optional"
	quantifierFixed    quantifierKindName = "fixed"
)

// Go's regexp is enough: \d is ASCII-only in both engines and the pattern has no other class.
var quantifierRange = regexp.MustCompile(`^\{(\d+)(?:(,)(\d*))?\}$`)

func quantifierKind(quantifier string) quantifierKindName {
	if quantifier == "?" {
		return quantifierOptional
	}
	rangeMatch := quantifierRange.FindStringSubmatch(quantifier)
	if rangeMatch == nil {
		return quantifierVariable
	}
	minimum, comma, maximum := rangeMatch[1], rangeMatch[2], rangeMatch[3]
	if comma == "" {
		return quantifierFixed
	}
	if maximum == "" {
		return quantifierVariable
	}
	if maximum == minimum {
		return quantifierFixed
	}
	if minimum == "0" && maximum == "1" {
		return quantifierOptional
	}
	return quantifierVariable
}

// budgetTokenGroups are the named groups of one budgetToken match that took part (a non-empty text), as the TS reads
// `token.name` for truthiness.
type budgetTokenGroups struct {
	backReference, classStart, classEnd, lookaround, open, close, alternation, quantifier string
}

// Track delimiters in one pass so unmatched opening brackets never rescan the rest of the pattern.
func budgetTokens(source string) []budgetTokenGroups {
	tokens := []budgetTokenGroups{}
	insideClass := false
	for _, match := range budgetToken.All(source) {
		named := func(name string) string {
			text, _ := match.Named(name)
			return text
		}
		token := budgetTokenGroups{
			backReference: named("backReference"),
			classStart:    named("classStart"),
			classEnd:      named("classEnd"),
			lookaround:    named("lookaround"),
			open:          named("open"),
			close:         named("close"),
			alternation:   named("alternation"),
			quantifier:    named("quantifier"),
		}
		if insideClass {
			if token.classEnd != "" {
				insideClass = false
			}
		} else if token.classStart != "" {
			insideClass = true
		} else {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

func isWithinBacktrackingBudget(source string) bool {
	if jskit.Length(source) > maxPatternLength {
		return false
	}
	groups := 0
	variable := 0
	optional := 0
	alternations := 0
	insideGroup := false
	// A top-level `|` leaves the leading `^` covering only the first branch.
	anchored := strings.HasPrefix(source, "^")
	for _, token := range budgetTokens(source) {
		if token.backReference != "" || token.lookaround != "" {
			return false
		}
		if token.alternation != "" && !insideGroup {
			anchored = false
		}
		if token.alternation != "" && insideGroup {
			alternations++
			if alternations > maxGroupAlternations {
				return false
			}
		}
		if token.open != "" {
			if insideGroup {
				return false
			}
			groups++
			if groups > maxGroups {
				return false
			}
			insideGroup = true
		}
		if token.close != "" {
			if jskit.Length(token.close) > 1 {
				return false
			}
			insideGroup = false
		}
		if token.quantifier == "" {
			continue
		}
		kind := quantifierKind(token.quantifier)
		if kind == quantifierVariable {
			variable++
			if variable > maxVariableQuantifiers {
				return false
			}
		}
		if kind == quantifierOptional {
			optional++
			if optional > maxOptionalQuantifiers {
				return false
			}
		}
	}
	return anchored || variable <= maxUnanchoredVariableQuantifiers
}

// compileRegExp is `new RegExp(source, flags)`; ok=false is the SyntaxError the TS catches.
func compileRegExp(source string, flags string) (compiled *jsre.Regexp, ok bool) {
	defer func() {
		if recover() != nil {
			compiled, ok = nil, false
		}
	}()
	return jsre.MustCompile(source, flags), true
}

func isSafeRegex(source string, flags string) bool {
	if !isWithinBacktrackingBudget(source) {
		return false
	}
	_, ok := compileRegExp(source, flags)
	return ok
}

// `./` and `./sub/` are webpack's documented forms; a trailing slash would double up in the match prefix.
func contextDirectory(file string, written string) string {
	joined := posixJoin(posixDirname(file), written)
	// `.replace(/(?<=.)\/$/, '')`: the slash goes unless nothing but a line terminator precedes it.
	if strings.HasSuffix(joined, "/") && len(joined) > 1 {
		preceding, _ := utf8.DecodeLastRuneInString(joined[:len(joined)-1])
		if preceding != '\n' && preceding != '\r' && preceding != '\u2028' && preceding != '\u2029' {
			return joined[:len(joined)-1]
		}
	}
	return joined
}

// `require.context(directory, useSubdirectories = true, regExp = /^\.\/.*$/)`.
func contextLoad(call *ast.Node, file string) FileMatchLoadResult {
	arguments := []*ast.Node{}
	for _, argument := range tsx.Arguments(call) {
		arguments = append(arguments, skipOuter(argument))
	}
	var directory, recursive, expression *ast.Node
	if len(arguments) > 0 {
		directory = arguments[0]
	}
	if len(arguments) > 1 {
		recursive = arguments[1]
	}
	if len(arguments) > 2 {
		expression = arguments[2]
	}
	if directory == nil || !ast.IsStringLiteralLike(directory) {
		return FileMatchLoadResult{Unresolvable: true}
	}
	directoryText := directory.Text()
	anyDepth := !relativePattern.MatchString(directoryText)
	aliasTail := ""
	if anyDepth {
		if match := aliasHead.Exec(directoryText); match != nil {
			if tail, defined := match.Group(1); defined {
				aliasTail = strings.TrimSuffix(tail, "/")
			}
		}
	}
	// A bare directory, or an alias with nothing after it, could be anywhere in the project.
	if anyDepth && aliasTail == "" {
		return unmatchedLoad(".", directoryText)
	}
	scope := contextDirectory(file, directoryText)
	if anyDepth {
		scope = aliasTail
	}
	// An alias folder cannot be named as one scope, so what the call cannot be followed on widens the match
	// to every file of those folders instead.
	unfollowed := func(pattern string, match FileMatch) FileMatchLoadResult {
		if anyDepth {
			return FileMatchLoadResult{FileMatch: &match}
		}
		return unmatchedLoad(scope, pattern)
	}
	match := FileMatch{
		Kind:      model.FileMatchKindContext,
		Directory: scope,
		Recursive: recursive == nil || recursive.Kind != ast.KindFalseKeyword,
		AnyDepth:  anyDepth,
	}
	if recursive != nil && recursive.Kind != ast.KindTrueKeyword && recursive.Kind != ast.KindFalseKeyword {
		widened := match
		widened.Recursive = true
		return unfollowed(directoryText, widened)
	}
	if expression == nil {
		return FileMatchLoadResult{FileMatch: &match}
	}
	if !ast.IsRegularExpressionLiteral(expression) {
		return unfollowed(directoryText, match)
	}
	literalText := expression.Text()
	split := strings.LastIndex(literalText, "/")
	source := literalText[1:split]
	flags := strings.NewReplacer("g", "", "y", "").Replace(literalText[split+1:])
	if isSafeRegex(source, flags) {
		match.Source = &source
		match.Flags = &flags
		return FileMatchLoadResult{FileMatch: &match}
	}
	return unfollowed(literalText, match)
}

// FileMatchLoad: aliasPaths may be nil.
// What a bundler pattern call loads, `Unresolvable` when its argument is not a literal this scan can
// follow, or the zero result for any other call.
func FileMatchLoad(call *ast.Node, file string, aliasPaths AliasPaths) FileMatchLoadResult {
	callee := tsx.Unreparse(call.Expression())
	if isImportMetaGlob(callee) {
		return globLoad(call, file, aliasPaths)
	}
	if isRequireContext(callee) {
		return contextLoad(call, file)
	}
	return FileMatchLoadResult{}
}

// fileMatchSite sits in the folder of the file that calls it, so it never counts as a load from anywhere.
func fileMatchSite(position Position, file string, fileMatch FileMatch) model.DynamicLoadSite {
	directory := posixDirname(file)
	return model.DynamicLoadSite{Line: position.Line, Column: position.Column, Directory: &directory, FileMatch: &fileMatch}
}

// PatternCallSite is the site a pattern call leaves: its matcher, or the folder whose files it may load. load is
// never the all-zero (undefined) result.
func PatternCallSite(position Position, file string, load FileMatchLoadResult) model.DynamicLoadSite {
	if load.Unresolvable {
		return model.DynamicLoadSite{Line: position.Line, Column: position.Column}
	}
	if load.FileMatch != nil {
		return fileMatchSite(position, file, *load.FileMatch)
	}
	directory := load.Unmatched.Directory
	pattern := load.Unmatched.Pattern
	return model.DynamicLoadSite{Line: position.Line, Column: position.Column, Directory: &directory, UnresolvedPattern: &pattern}
}

// The nearest package folder above the file, which a root-absolute glob is resolved against.
func packageDirectoryOf(file string, packageDirectories []string) string {
	nearest := ""
	for _, directory := range packageDirectories {
		if strings.HasPrefix(file, directory+"/") && len(directory) > len(nearest) {
			nearest = directory
		}
	}
	return nearest
}

func createMatcher(match FileMatch, packageDirectory string) func(candidate string) bool {
	if match.Kind == model.FileMatchKindGlob {
		inPackage := func(pattern string) *system.GlobPattern {
			if strings.HasPrefix(pattern, "/") {
				pattern = posixJoin(packageDirectory, pattern[1:])
			}
			return system.GlobExpression(pattern, system.GlobOptions{CharacterClasses: true})
		}
		include := []*system.GlobPattern{}
		for _, pattern := range match.Include {
			include = append(include, inPackage(pattern))
		}
		exclude := []*system.GlobPattern{}
		for _, pattern := range match.Exclude {
			exclude = append(exclude, inPackage(pattern))
		}
		return func(candidate string) bool {
			included := false
			for _, pattern := range include {
				if pattern.Test(candidate) {
					included = true
					break
				}
			}
			if !included {
				return false
			}
			for _, pattern := range exclude {
				if pattern.Test(candidate) {
					return false
				}
			}
			return true
		}
	}
	prefix := ""
	if match.Directory != "." {
		prefix = match.Directory + "/"
	}
	var expression *jsre.Regexp
	if match.Source != nil {
		flags := ""
		if match.Flags != nil {
			flags = *match.Flags
		}
		expression = jsre.MustCompile(*match.Source, flags)
	}
	recursive := match.Recursive
	matchesInside := func(inside string) bool {
		if !recursive && strings.Contains(inside, "/") {
			return false
		}
		if jskit.Length(inside) > maxMatchedPathLength {
			return true
		}
		return expression == nil || expression.Test("./"+inside)
	}
	if match.AnyDepth {
		marker := "/" + prefix
		return func(candidate string) bool {
			padded := "/" + candidate
			for at := strings.Index(padded, marker); at != -1; {
				if matchesInside(candidate[at+len(prefix):]) {
					return true
				}
				next := strings.Index(padded[at+1:], marker)
				if next == -1 {
					break
				}
				at = at + 1 + next
			}
			return false
		}
	}
	return func(candidate string) bool {
		return strings.HasPrefix(candidate, prefix) && matchesInside(candidate[len(prefix):])
	}
}

type distinctPattern struct {
	fileMatch        FileMatch
	packageDirectory string
	callers          *jskit.Set[string]
}

// patternKey stands for JSON.stringify([packageDirectory, fileMatch]): any injective text serves, the key only
// tells identical pattern calls apart.
func patternKey(packageDirectory string, fileMatch FileMatch) string {
	parts := []string{strconv.Quote(packageDirectory), strconv.Quote(string(fileMatch.Kind))}
	for _, include := range fileMatch.Include {
		parts = append(parts, "i"+strconv.Quote(include))
	}
	for _, exclude := range fileMatch.Exclude {
		parts = append(parts, "e"+strconv.Quote(exclude))
	}
	parts = append(parts, strconv.Quote(fileMatch.Directory), strconv.FormatBool(fileMatch.Recursive), strconv.FormatBool(fileMatch.AnyDepth))
	if fileMatch.Source != nil {
		parts = append(parts, "s"+strconv.Quote(*fileMatch.Source))
	}
	if fileMatch.Flags != nil {
		parts = append(parts, "f"+strconv.Quote(*fileMatch.Flags))
	}
	return strings.Join(parts, ",")
}

// Identical pattern calls load the same files, so a generated project repeating one call thousands of times
// still matches it once.
func distinctPatterns(files []string, usages []model.ModuleUsage, packageDirectories []string) []*distinctPattern {
	patterns := jskit.NewMap[string, *distinctPattern]()
	for position, usage := range usages {
		for _, site := range usage.DynamicUnresolved {
			if site.FileMatch == nil {
				continue
			}
			packageDirectory := packageDirectoryOf(files[position], packageDirectories)
			key := patternKey(packageDirectory, *site.FileMatch)
			pattern, found := patterns.Get(key)
			if !found {
				pattern = &distinctPattern{fileMatch: *site.FileMatch, packageDirectory: packageDirectory, callers: jskit.NewSet[string]()}
			}
			pattern.callers.Add(files[position])
			patterns.Set(key, pattern)
		}
	}
	return patterns.Values()
}

// FileMatchImports is every project file the scanned files' pattern calls load, as imports of all their exports.
// packageDirectories may be nil (the TS default []).
func FileMatchImports(files []string, usages []model.ModuleUsage, packageDirectories []string) []model.ModuleImport {
	imports := []model.ModuleImport{}
	var remaining *jskit.Set[string]
	for _, pattern := range distinctPatterns(files, usages, packageDirectories) {
		matches := createMatcher(pattern.fileMatch, pattern.packageDirectory)
		// A call does not load the file it is written in, but the same pattern called elsewhere does.
		loadsFile := func(candidate string) bool {
			return pattern.callers.Len() > 1 || !pattern.callers.Has(candidate)
		}
		// Every match imports all exports. Later patterns can only add previously unmatched files.
		if remaining == nil {
			remaining = jskit.NewSet(files...)
		}
		for _, candidate := range remaining.Values() {
			if !loadsFile(candidate) || !matches(candidate) {
				continue
			}
			imports = append(imports, model.ModuleImport{To: candidate, Names: model.ImportedNames{All: true}})
			remaining.Delete(candidate)
		}
		if remaining.Len() == 0 {
			break
		}
	}
	return imports
}
