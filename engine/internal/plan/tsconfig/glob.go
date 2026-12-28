package tsconfig

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// The regular expressions TypeScript builds from wildcard specs only ever match whole path segments, so
// wildcardSet matches them segment by segment instead of backtracking through the joined expression. A spec
// whose root holds a separator (a UNC path) falls back to the expression itself.

type globTokenKind int

const (
	tokenLiteral globTokenKind = iota
	// tokenAnyChar is `?`: any character.
	tokenAnyChar
	// tokenFirstChar is a leading `?`: any character but a dot.
	tokenFirstChar
	// tokenStar is `*` after the first character.
	tokenStar
	// tokenLeadingStar is a leading `*`: nothing, or a first character other than a dot followed by `*`.
	tokenLeadingStar
)

type globToken struct {
	kind globTokenKind
	char rune
}

type globComponent struct {
	doubleStar bool
	literal    bool
	tokens     []globToken
	// star is the index of the only star token, or -1.
	star int
	// skipsPackageFolders is TypeScript's implicit exclusion of node_modules, bower_components and
	// jspm_packages before a component with a wildcard or an escaped character.
	skipsPackageFolders bool
}

type specMatcher struct {
	usage         wildcardUsage
	caseSensitive bool
	// empty is the "" spec, whose expression matches only an empty path or, when excluding, a leading slash.
	empty      bool
	components []globComponent
}

// wildcardSet is a set of specs compiled for one usage; a path matches when any spec does.
type wildcardSet struct {
	specs    []*specMatcher
	fallback *regexp2.Regexp
}

// compileWildcards returns nil when no spec gives a pattern, like getRegularExpressionForWildcard.
func compileWildcards(specs []string, basePath string, usage wildcardUsage, caseSensitive bool) *wildcardSet {
	set := &wildcardSet{}
	for _, spec := range specs {
		if spec == "" {
			set.specs = append(set.specs, &specMatcher{usage: usage, caseSensitive: caseSensitive, empty: true})
			continue
		}
		matcher, ok, exact := compileSpec(spec, basePath, usage, caseSensitive)
		if !exact {
			pattern := regularExpressionForWildcard(specs, basePath, usage)
			return &wildcardSet{fallback: compilePattern(pattern, caseSensitive)}
		}
		if ok {
			set.specs = append(set.specs, matcher)
		}
	}
	if len(set.specs) == 0 {
		return nil
	}
	return set
}

// compileFileWildcards compiles each include for files on its own, as includeFilePatterns are.
func compileFileWildcards(specs []string, basePath string, caseSensitive bool) []*wildcardSet {
	if len(specs) == 0 {
		return nil
	}
	sets := []*wildcardSet{}
	for _, spec := range specs {
		if spec == "" {
			sets = append(sets, &wildcardSet{specs: []*specMatcher{{usage: usageFiles, caseSensitive: caseSensitive, empty: true}}})
			continue
		}
		matcher, ok, exact := compileSpec(spec, basePath, usageFiles, caseSensitive)
		switch {
		case !exact:
			pattern, _ := subPatternFromSpec(spec, basePath, usageFiles)
			sets = append(sets, &wildcardSet{fallback: compilePattern("^"+pattern+"$", caseSensitive)})
		case ok:
			sets = append(sets, &wildcardSet{specs: []*specMatcher{matcher}})
		}
	}
	return sets
}

func compileSpec(spec, basePath string, usage wildcardUsage, caseSensitive bool) (matcher *specMatcher, ok, exact bool) {
	components := tspath.GetNormalizedPathComponents(spec, basePath)
	last := components[len(components)-1]
	if usage != usageExclude && last == "**" {
		return nil, false, true
	}
	components[0] = tspath.RemoveTrailingDirectorySeparator(components[0])
	if strings.Contains(components[0], "/") {
		return nil, false, false
	}
	if isImplicitGlob(last) {
		components = append(components, "**", "*")
	}
	if len(components) >= 63 {
		return nil, false, false
	}
	matcher = &specMatcher{usage: usage, caseSensitive: caseSensitive}
	for _, component := range components {
		if component == "**" {
			matcher.components = append(matcher.components, globComponent{doubleStar: true})
			continue
		}
		matcher.components = append(matcher.components, compileComponent(component, usage))
	}
	return matcher, true, true
}

func compileComponent(component string, usage wildcardUsage) globComponent {
	var result globComponent
	if usage != usageExclude {
		switch {
		case strings.HasPrefix(component, "*"):
			result.tokens = append(result.tokens, globToken{kind: tokenLeadingStar})
			component = component[1:]
			result.skipsPackageFolders = true
		case strings.HasPrefix(component, "?"):
			result.tokens = append(result.tokens, globToken{kind: tokenFirstChar})
			component = component[1:]
			result.skipsPackageFolders = true
		}
	}
	literal := len(result.tokens) == 0
	for _, char := range component {
		switch char {
		case '*':
			result.tokens = append(result.tokens, globToken{kind: tokenStar})
			literal = false
		case '?':
			result.tokens = append(result.tokens, globToken{kind: tokenAnyChar})
			literal = false
		default:
			result.tokens = append(result.tokens, globToken{kind: tokenLiteral, char: char})
		}
		if !isPlainPatternChar(char) {
			result.skipsPackageFolders = usage != usageExclude
		}
	}
	result.literal = literal
	result.star = -1
	for index, token := range result.tokens {
		if token.kind == tokenStar || token.kind == tokenLeadingStar {
			if result.star >= 0 {
				result.star = -1
				break
			}
			result.star = index
		}
	}
	return result
}

// isPlainPatternChar is a character TypeScript's reservedCharacterPattern leaves alone.
func isPlainPatternChar(char rune) bool {
	return char < 0x80 && (char == '_' || char == '/' || char >= '0' && char <= '9' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z') || isJSSpace(char)
}

// wildcardState is how far each spec of a set got through the segments of a directory: bit i means the
// segments so far can end just before component i. A fallback set keeps the directory path instead.
type wildcardState struct {
	bits []uint64
	path string
}

// start consumes the segments of an absolute directory path.
func (set *wildcardSet) start(path string) wildcardState {
	if set.fallback != nil {
		return wildcardState{path: path}
	}
	segments := pathSegments(path)
	state := wildcardState{bits: make([]uint64, len(set.specs))}
	for index, spec := range set.specs {
		state.bits[index] = spec.initial(segments)
		for _, segment := range segments {
			state.bits[index] = spec.step(state.bits[index], segment, false)
		}
	}
	return state
}

// step consumes one more segment, the name of a directory or, when last, of a file.
func (set *wildcardSet) step(state wildcardState, name string, last bool) wildcardState {
	if set.fallback != nil {
		return wildcardState{path: tspath.CombinePaths(state.path, name)}
	}
	next := wildcardState{bits: make([]uint64, len(state.bits))}
	for index, spec := range set.specs {
		next.bits[index] = spec.step(state.bits[index], name, last)
	}
	return next
}

// matches reports whether the path a state consumed matches any spec of the set.
func (set *wildcardSet) matches(state wildcardState) bool {
	if set.fallback != nil {
		return matches(set.fallback, state.path)
	}
	for index, spec := range set.specs {
		if spec.accepts(state.bits[index]) {
			return true
		}
	}
	return false
}

// matchesChild is step followed by matches without keeping the state.
func (set *wildcardSet) matchesChild(state wildcardState, name string, last bool) bool {
	if set.fallback != nil {
		return matches(set.fallback, tspath.CombinePaths(state.path, name))
	}
	for index, spec := range set.specs {
		if spec.accepts(spec.step(state.bits[index], name, last)) {
			return true
		}
	}
	return false
}

// matchPath tests a whole absolute file path.
func (set *wildcardSet) matchPath(path string) bool {
	if set.fallback != nil {
		return matches(set.fallback, path)
	}
	segments := pathSegments(path)
	for _, spec := range set.specs {
		state := spec.initial(segments)
		for index, segment := range segments {
			state = spec.step(state, segment, index == len(segments)-1)
		}
		if spec.accepts(state) {
			return true
		}
	}
	return false
}

// emptyAccepts marks the "" exclude spec, which matches every path starting with a slash.
const emptyAccepts = 1

func (spec *specMatcher) initial(segments []string) uint64 {
	if spec.empty {
		if spec.usage == usageExclude && segments[0] == "" {
			return emptyAccepts
		}
		return 0
	}
	return spec.closure(1)
}

func (spec *specMatcher) closure(state uint64) uint64 {
	for index := range spec.components {
		if state&(1<<index) != 0 && spec.components[index].doubleStar {
			state |= 1 << (index + 1)
		}
	}
	return state
}

func (spec *specMatcher) step(state uint64, segment string, last bool) uint64 {
	if spec.empty || state == 0 {
		return state
	}
	count := len(spec.components)
	var next uint64
	if spec.usage == usageExclude {
		next = state & (1 << count)
	}
	for index := range spec.components {
		if state&(1<<index) == 0 {
			continue
		}
		component := &spec.components[index]
		if component.doubleStar {
			if spec.usage == usageExclude || spec.recursiveSegment(segment) {
				next |= 1 << index
			}
			continue
		}
		if component.skipsPackageFolders && spec.isPackageFolder(segment) {
			continue
		}
		if spec.matchComponent(component, segment, last) {
			next |= 1 << (index + 1)
		}
	}
	return spec.closure(next)
}

func (spec *specMatcher) accepts(state uint64) bool {
	if spec.empty {
		return state == emptyAccepts
	}
	if spec.usage == usageDirectories {
		return state != 0
	}
	return state&(1<<len(spec.components)) != 0
}

// recursiveSegment is a segment `**` may cross when including: not hidden and not a package folder.
func (spec *specMatcher) recursiveSegment(segment string) bool {
	return segment != "" && segment[0] != '.' && !spec.isPackageFolder(segment)
}

func (spec *specMatcher) isPackageFolder(segment string) bool {
	for _, folder := range [...]string{"node_modules", "bower_components", "jspm_packages"} {
		if spec.equal(segment, folder) {
			return true
		}
	}
	return false
}

func (spec *specMatcher) equal(left, right string) bool {
	if spec.caseSensitive {
		return left == right
	}
	for left != "" && right != "" {
		leftRune, leftSize := utf8.DecodeRuneInString(left)
		rightRune, rightSize := utf8.DecodeRuneInString(right)
		if canonicalRune(leftRune) != canonicalRune(rightRune) {
			return false
		}
		left, right = left[leftSize:], right[rightSize:]
	}
	return left == "" && right == ""
}

func (spec *specMatcher) equalRune(left, right rune) bool {
	if spec.caseSensitive {
		return left == right
	}
	return canonicalRune(left) == canonicalRune(right)
}

// canonicalRune is the case folding of a JavaScript regular expression with the i flag and without u.
func canonicalRune(char rune) rune {
	if char < 0x80 {
		if char >= 'a' && char <= 'z' {
			return char - ('a' - 'A')
		}
		return char
	}
	upper := unicode.ToUpper(char)
	if char >= 0x80 && upper < 0x80 {
		return char
	}
	return upper
}

func (spec *specMatcher) matchComponent(component *globComponent, segment string, lastSegment bool) bool {
	if component.literal {
		for _, token := range component.tokens {
			char, size := utf8.DecodeRuneInString(segment)
			if size == 0 || !spec.equalRune(char, token.char) {
				return false
			}
			segment = segment[size:]
		}
		return segment == ""
	}
	var charBuffer [64]rune
	chars := charBuffer[:0]
	for _, char := range segment {
		chars = append(chars, char)
	}
	if component.star >= 0 {
		return spec.matchSingleStar(component, chars, lastSegment)
	}
	return spec.matchTokens(component.tokens, chars, lastSegment)
}

// matchSingleStar matches tokens holding one star: the tokens around it fix the characters it consumes.
func (spec *specMatcher) matchSingleStar(component *globComponent, chars []rune, lastSegment bool) bool {
	before, after := component.tokens[:component.star], component.tokens[component.star+1:]
	if len(chars) < len(before)+len(after) {
		return false
	}
	end := len(chars) - len(after)
	if !spec.matchFixed(before, chars[:len(before)]) || !spec.matchFixed(after, chars[end:]) {
		return false
	}
	start := len(before)
	if component.tokens[component.star].kind == tokenLeadingStar {
		if start == end {
			return true
		}
		if chars[start] == '.' {
			return false
		}
		start++
	}
	for index := start; index < end; index++ {
		if !spec.starConsumes(chars, index, lastSegment) {
			return false
		}
	}
	return true
}

// matchFixed matches tokens without a star against as many characters.
func (spec *specMatcher) matchFixed(tokens []globToken, chars []rune) bool {
	for index, token := range tokens {
		switch token.kind {
		case tokenLiteral:
			if !spec.equalRune(chars[index], token.char) {
				return false
			}
		case tokenFirstChar:
			if chars[index] == '.' {
				return false
			}
		}
	}
	return true
}

// matchTokens matches a segment against glob tokens with a dynamic program over suffixes: next[c] tells whether
// the tokens after the current one match chars[c:].
func (spec *specMatcher) matchTokens(tokens []globToken, chars []rune, lastSegment bool) bool {
	var buffers [2][65]bool
	var current, next []bool
	if len(chars) < len(buffers[0]) {
		current, next = buffers[0][:len(chars)+1], buffers[1][:len(chars)+1]
	} else {
		current, next = make([]bool, len(chars)+1), make([]bool, len(chars)+1)
	}
	next[len(chars)] = true
	for tokenIndex := len(tokens) - 1; tokenIndex >= 0; tokenIndex-- {
		token := tokens[tokenIndex]
		for charIndex := len(chars); charIndex >= 0; charIndex-- {
			matched := false
			hasChar := charIndex < len(chars)
			switch token.kind {
			case tokenLiteral:
				matched = hasChar && spec.equalRune(chars[charIndex], token.char) && next[charIndex+1]
			case tokenAnyChar:
				matched = hasChar && next[charIndex+1]
			case tokenFirstChar:
				matched = hasChar && chars[charIndex] != '.' && next[charIndex+1]
			case tokenStar:
				matched = next[charIndex] || hasChar && spec.starConsumes(chars, charIndex, lastSegment) && current[charIndex+1]
			case tokenLeadingStar:
				matched = next[charIndex] || hasChar && chars[charIndex] != '.' && spec.starMatches(chars, charIndex+1, next, lastSegment)
			}
			current[charIndex] = matched
		}
		current, next = next, current
	}
	return next[0]
}

// starMatches reports whether a star consuming chars from index on lets the following tokens match.
func (spec *specMatcher) starMatches(chars []rune, index int, next []bool, lastSegment bool) bool {
	for ; ; index++ {
		if next[index] {
			return true
		}
		if index == len(chars) || !spec.starConsumes(chars, index, lastSegment) {
			return false
		}
	}
}

// starConsumes reports whether a `*` may consume the character at index: when including files, a dot may not
// start the `.min.js` that ends the path.
func (spec *specMatcher) starConsumes(chars []rune, index int, lastSegment bool) bool {
	if spec.usage != usageFiles || chars[index] != '.' || !lastSegment || len(chars)-index != len(".min.js") {
		return true
	}
	return !spec.equal(string(chars[index+1:]), "min.js")
}
