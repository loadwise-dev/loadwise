// Glob matching. Kept in step with lib/shared/system/glob.ts, which the Node API and the GitHub Action use.
package system

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// One glob dialect for every loadwise pattern (config ignore and overrides, workspace package lists, entry-point
// paths named by tool configs): `*` matches within a folder, `**` any depth, `?` one character and `{a,b}`
// alternatives. Tool configs such as mocha also expand `[abc]`, `[a-z]` and `[!abc]` classes, so their callers
// opt in; loadwise's own config keeps brackets literal for folder names such as Next.js `[id]`.
//
// Patterns and paths are read as UTF-16 code units, as the TypeScript indexes them, so `?` matches one unit.

const maxBraceDepth = 8

// GlobOptions is GlobOptions of glob.ts.
type GlobOptions struct {
	CharacterClasses bool
}

// characterClass is CharacterClass: the index of its closing bracket and the source of a regular expression for it.
type characterClass struct {
	end    int
	source string
}

const (
	openBracket  uint16 = '['
	closeBracket uint16 = ']'
	openBrace    uint16 = '{'
	closeBrace   uint16 = '}'
	slash        uint16 = '/'
	star         uint16 = '*'
	comma        uint16 = ','
)

// unitsToString turns code units back into text; a lone surrogate becomes U+FFFD.
func unitsToString(units []uint16) string {
	return string(utf16.Decode(units))
}

// indexOfUnit is `pattern.indexOf(unit, from)`.
func indexOfUnit(pattern []uint16, unit uint16, from int) int {
	if from < 0 {
		from = 0
	}
	for index := from; index < len(pattern); index++ {
		if pattern[index] == unit {
			return index
		}
	}
	return -1
}

// unitAt is `pattern[index]`; ok is false for `undefined`.
func unitAt(pattern []uint16, index int) (uint16, bool) {
	if index < 0 || index >= len(pattern) {
		return 0, false
	}
	return pattern[index], true
}

// unitIs is `pattern[index] === unit`.
func unitIs(pattern []uint16, index int, unit uint16) bool {
	found, ok := unitAt(pattern, index)
	return ok && found == unit
}

// compilesAsRegExp is the `try { new RegExp(source) } catch { return }` check.
func compilesAsRegExp(source string) bool {
	_, err := jsre.Compile(source, "")
	return err == nil
}

// A class never matches a slash. Empty, slash-holding or invalid classes such as `[!]` or `[z-a]` stay literal.
func characterClassAt(pattern []uint16, start int, options GlobOptions) (characterClass, bool) {
	if !options.CharacterClasses || !unitIs(pattern, start, openBracket) {
		return characterClass{}, false
	}
	end := indexOfUnit(pattern, closeBracket, start+1)
	if end <= start+1 {
		return characterClass{}, false
	}
	body := pattern[start+1 : end]
	negated := body[0] == '!' || body[0] == '^'
	members := body
	if negated {
		members = body[1:]
	}
	if len(members) == 0 || slices.Contains(members, slash) {
		return characterClass{}, false
	}
	// A leading hyphen stays literal rather than starting a range from the added slash.
	memberUnits := make([]uint16, 0, len(members)+1)
	for index, unit := range members {
		if unit == '\\' || unit == '[' || unit == '^' || unit == '-' && index == 0 {
			memberUnits = append(memberUnits, '\\')
		}
		memberUnits = append(memberUnits, unit)
	}
	memberSource := unitsToString(memberUnits)
	var classSource string
	if negated {
		classSource = "[^/" + memberSource + "]"
	} else {
		classSource = "(?!/)[" + memberSource + "]"
	}
	if !compilesAsRegExp(classSource) {
		return characterClass{}, false
	}
	return characterClass{end: end, source: classSource}, true
}

// pairBraces maps each opening brace that has a closing brace to whether it is a real alternation group. Braces nested
// deeper than maxBraceDepth stay paired but literal, so their commas and closers never alter an outer group.
// Braces inside a character class are class members, not groups.
func pairBraces(pattern []uint16, options GlobOptions) map[int]bool {
	closeOfOpen := map[int]int{}
	openIndexes := []int{}
	for index := 0; index < len(pattern); {
		class, isClass := characterClassAt(pattern, index, options)
		if !isClass && pattern[index] == openBrace {
			openIndexes = append(openIndexes, index)
		} else if pattern[index] == closeBrace && len(openIndexes) > 0 {
			opened := openIndexes[len(openIndexes)-1]
			openIndexes = openIndexes[:len(openIndexes)-1]
			closeOfOpen[opened] = index
		}
		if isClass {
			index = class.end + 1
		} else {
			index++
		}
	}
	// Unmatched openings stay literal and must not count toward the nesting depth of real pairs.
	pairs := map[int]bool{}
	pairedCloses := []int{}
	for index := 0; index < len(pattern); index++ {
		if closeIndex, opens := closeOfOpen[index]; opens {
			pairs[index] = len(pairedCloses) < maxBraceDepth
			pairedCloses = append(pairedCloses, closeIndex)
		} else if len(pairedCloses) > 0 && pairedCloses[len(pairedCloses)-1] == index {
			pairedCloses = pairedCloses[:len(pairedCloses)-1]
		}
	}
	return pairs
}

type characterTest func(character uint16) bool

type globNodeKind int

const (
	globOne globNodeKind = iota
	globMany
	globEither
)

// globNode is GlobNode: one character, any run of characters from a set, or alternative sequences.
type globNode struct {
	kind    globNodeKind
	accepts characterTest
	options [][]*globNode
}

// globState is GlobState, the automaton's states: one that reads a character, or one that moves on without reading.
// State 0 accepts.
type globState struct {
	accepts characterTest
	next    []int
}

func isLineTerminator(character uint16) bool {
	return character == '\n' || character == '\r' || character == 0x2028 || character == 0x2029
}

func notSlash(character uint16) bool { return character != slash }

// notLineTerminator is what a regular expression's `.` reads without the dotAll flag, which the earlier compiled
// patterns used.
func notLineTerminator(character uint16) bool { return !isLineTerminator(character) }

func anything(uint16) bool { return true }

func literal(expected uint16) *globNode {
	return &globNode{kind: globOne, accepts: func(character uint16) bool { return character == expected }}
}

func characterClassTest(source string) characterTest {
	expression := jsre.MustCompile("^"+source+"$", "")
	return func(character uint16) bool {
		return expression.Test(unitsToString([]uint16{character}))
	}
}

var (
	repeatedAnyDepth = regexp.MustCompile(`(?:\*\*/)+`) // no class, dot or boundary: plain RE2 semantics agree
	repeatedStars    = regexp.MustCompile(`\*{3,}`)     // likewise
)

type openBraceEntry struct {
	group     bool
	options   [][]*globNode
	enclosing []*globNode
}

func parseGlob(rawPattern string, options GlobOptions) []*globNode {
	pattern := utf16.Encode([]rune(repeatedStars.ReplaceAllString(repeatedAnyDepth.ReplaceAllString(rawPattern, "**/"), "**")))
	sequence := []*globNode{}
	bracePairs := pairBraces(pattern, options)
	// Literal braces only mark their nesting; a group keeps its finished alternatives and the enclosing sequence.
	openBraces := []*openBraceEntry{}
	for index := 0; index < len(pattern); {
		character := pattern[index]
		class, isClass := characterClassAt(pattern, index, options)
		var innermost *openBraceEntry
		if len(openBraces) > 0 {
			innermost = openBraces[len(openBraces)-1]
		}
		width := 1
		_, pairedBrace := bracePairs[index]
		switch {
		case isClass:
			sequence = append(sequence, &globNode{kind: globOne, accepts: characterClassTest(class.source)})
			width = class.end - index + 1
		case character == star && unitIs(pattern, index+1, star):
			slashFollows := unitIs(pattern, index+2, slash)
			anyDepth := &globNode{kind: globMany, accepts: notLineTerminator}
			if slashFollows {
				sequence = append(sequence, &globNode{kind: globEither, options: [][]*globNode{{}, {anyDepth, literal(slash)}}})
				width = 3
			} else {
				sequence = append(sequence, anyDepth)
				width = 2
			}
		case character == star:
			sequence = append(sequence, &globNode{kind: globMany, accepts: notSlash})
		case character == '?':
			sequence = append(sequence, &globNode{kind: globOne, accepts: notSlash})
		case character == openBrace && pairedBrace:
			if bracePairs[index] {
				openBraces = append(openBraces, &openBraceEntry{group: true, options: [][]*globNode{}, enclosing: sequence})
				sequence = []*globNode{}
			} else {
				openBraces = append(openBraces, &openBraceEntry{group: false})
				sequence = append(sequence, literal(openBrace))
			}
		case character == comma && innermost != nil && innermost.group:
			innermost.options = append(innermost.options, sequence)
			sequence = []*globNode{}
		case character == closeBrace && innermost != nil:
			openBraces = openBraces[:len(openBraces)-1]
			if innermost.group {
				innermost.options = append(innermost.options, sequence)
				sequence = innermost.enclosing
				sequence = append(sequence, &globNode{kind: globEither, options: innermost.options})
			} else {
				sequence = append(sequence, literal(closeBrace))
			}
		default:
			sequence = append(sequence, literal(character))
		}
		index += width
	}
	return sequence
}

// compileSequence builds the states for `nodes` that continue to state `next`, and returns the first one.
func compileSequence(nodes []*globNode, next int, states *[]globState) int {
	start := next
	push := func(state globState) int {
		*states = append(*states, state)
		return len(*states) - 1
	}
	for index := len(nodes) - 1; index >= 0; index-- {
		node := nodes[index]
		switch node.kind {
		case globOne:
			start = push(globState{accepts: node.accepts, next: []int{start}})
		case globEither:
			options := make([]int, 0, len(node.options))
			for _, option := range node.options {
				options = append(options, compileSequence(option, start, states))
			}
			start = push(globState{next: options})
		default:
			loop := push(globState{next: []int{}})
			body := push(globState{accepts: node.accepts, next: []int{loop}})
			(*states)[loop].next = []int{body, start}
			start = loop
		}
	}
	return start
}

// globStep is GlobStep: a set of automaton states reached after some prefix of the path, with its transitions as
// they are first needed.
type globStep struct {
	states    []int
	accepting bool
	cached    bool
	next      map[uint16]*globStep
}

// Paths share few distinct characters and state sets, so a few hundred cached steps cover a scan. Past any limit,
// new steps and transitions are still computed but no longer cached, which bounds the memory of one pattern.
const (
	maxCachedSteps       = 512
	maxCachedTransitions = 4096
	// maxCachedStates is the automaton states that all cached steps hold together, so wide brace groups cannot fill
	// the cache with large sets.
	maxCachedStates = 65_536
)

// GlobPattern is a compiled pattern. Matching follows every position of the pattern at once (a Thompson automaton),
// so its time is linear in the path for any pattern: a regular expression of several `*` backtracks polynomially on
// a near miss, and config ignores, workspace lists and tool configs from a scanned repository all supply patterns.
// Each set of positions and its transitions are cached as they are met (a lazily built DFA), so a repeated match
// costs about one map lookup per character. The caches are guarded by a mutex because programs run in parallel.
type GlobPattern struct {
	mutex             sync.RWMutex
	states            []globState
	steps             map[string]*globStep
	initial           *globStep
	cachedTransitions int
	cachedStates      int
}

func newGlobPattern(nodes []*globNode) *GlobPattern {
	pattern := &GlobPattern{states: []globState{{next: []int{}}}, steps: map[string]*globStep{}}
	pattern.initial = pattern.step([]int{compileSequence(nodes, 0, &pattern.states)})
	return pattern
}

// Test reports whether the whole text matches. The text is read as code units, as a regular expression without the
// unicode flag reads them. They are decoded as they are read: one pattern is tested against every file of a project,
// and converting each name first was most of that cost.
func (pattern *GlobPattern) Test(text string) bool {
	pattern.mutex.RLock()
	current := pattern.initial
	for offset, character := range text {
		if len(current.states) == 0 {
			break
		}
		var next *globStep
		if character > 0xFFFF {
			high, low := utf16.EncodeRune(character)
			if middle := current.next[uint16(high)]; middle != nil {
				next = middle.next[uint16(low)]
			}
		} else {
			next = current.next[uint16(character)]
		}
		if next == nil {
			// Cached steps never move. Resume at this step under the write
			// lock and recheck transitions another writer may have added.
			pattern.mutex.RUnlock()
			return pattern.matchFrom(current, text[offset:])
		}
		current = next
	}
	pattern.mutex.RUnlock()
	return current.accepting
}

func (pattern *GlobPattern) matchFrom(current *globStep, text string) bool {
	pattern.mutex.Lock()
	defer pattern.mutex.Unlock()
	for _, character := range text {
		if len(current.states) == 0 {
			break
		}
		if character > 0xFFFF {
			high, low := utf16.EncodeRune(character)
			current = pattern.transition(pattern.transition(current, uint16(high)), uint16(low))
		} else {
			current = pattern.transition(current, uint16(character))
		}
	}
	return current.accepting
}

// transition is the step after reading one code unit in `current`.
func (pattern *GlobPattern) transition(current *globStep, character uint16) *globStep {
	following, known := current.next[character]
	if !known {
		following = pattern.advance(current, character)
		// A transition to an uncached step would keep that step alive outside the caps.
		if following.cached && pattern.cachedTransitions < maxCachedTransitions {
			current.next[character] = following
			pattern.cachedTransitions++
		}
	}
	return following
}

func (pattern *GlobPattern) advance(current *globStep, character uint16) *globStep {
	targets := []int{}
	for _, state := range current.states {
		accepts, next := pattern.states[state].accepts, pattern.states[state].next
		if accepts != nil && accepts(character) {
			targets = append(targets, next...)
		}
	}
	return pattern.step(targets)
}

// step is the step for the reading states and the accepting state reachable from `from` without reading a character.
func (pattern *GlobPattern) step(from []int) *globStep {
	reached := map[int]bool{}
	pending := slices.Clone(from)
	for len(pending) > 0 {
		state := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if reached[state] {
			continue
		}
		reached[state] = true
		if pattern.states[state].accepts == nil {
			pending = append(pending, pattern.states[state].next...)
		}
	}
	states := make([]int, 0, len(reached))
	for state := range reached {
		if state == 0 || pattern.states[state].accepts != nil {
			states = append(states, state)
		}
	}
	slices.Sort(states)
	names := make([]string, len(states))
	for index, state := range states {
		names[index] = strconv.Itoa(state)
	}
	key := strings.Join(names, ",")
	if cached, known := pattern.steps[key]; known {
		return cached
	}
	cache := len(pattern.steps) < maxCachedSteps && pattern.cachedStates+len(states) <= maxCachedStates
	created := &globStep{states: states, accepting: slices.Contains(states, 0), cached: cache, next: map[uint16]*globStep{}}
	if cache {
		pattern.steps[key] = created
		pattern.cachedStates += len(states)
	}
	return created
}

// GlobExpression compiles `pattern`; the options default to none.
func GlobExpression(pattern string, options ...GlobOptions) *GlobPattern {
	return newGlobPattern(parseGlob(pattern, globOptionsOf(options)))
}

func globOptionsOf(options []GlobOptions) GlobOptions {
	if len(options) > 0 {
		return options[0]
	}
	return GlobOptions{}
}

func normalizeGlob(pattern string) string {
	withoutDot := strings.TrimPrefix(NormalizeSlashes(pattern), "./")
	return strings.TrimSuffix(withoutDot, "/")
}

// globOrDescendant is the pattern itself or anything below the folder it names.
func globOrDescendant(pattern string) *GlobPattern {
	below := &globNode{kind: globEither, options: [][]*globNode{{}, {literal(slash), {kind: globMany, accepts: anything}}}}
	return newGlobPattern(append(parseGlob(pattern, GlobOptions{}), below))
}

// CreateGlobMatcher: a pattern also matches everything below a folder it names, so "generated" and "generated/**"
// agree.
func CreateGlobMatcher(patterns []string) func(relativeFile string) bool {
	if len(patterns) == 0 {
		return func(string) bool { return false }
	}
	expressions := make([]*GlobPattern, len(patterns))
	for index, pattern := range patterns {
		expressions[index] = globOrDescendant(normalizeGlob(pattern))
	}
	return func(relativeFile string) bool {
		for _, expression := range expressions {
			if expression.Test(relativeFile) {
				return true
			}
		}
		return false
	}
}

// IgnorePattern is `string | { include: string }` (hoisted to model, where it is declared).
type IgnorePattern = model.IgnorePattern

// anchoredSegments: double stars and brace alternatives spanning a slash can consume multiple segments.
func anchoredSegments(pattern string) []*GlobPattern {
	segments := []*GlobPattern{}
	for segment := range strings.SplitSeq(pattern, "/") {
		if strings.Contains(segment, "**") || len(pairBraces(utf16.Encode([]rune(segment)), GlobOptions{})) < strings.Count(segment, "{") {
			break
		}
		segments = append(segments, GlobExpression(segment))
	}
	return segments
}

type ignoreRule struct {
	pattern         *GlobPattern
	includeSegments []*GlobPattern
	include         bool
}

// CreateIgnoreMatcher: config ignores apply the last matching rule. Prune an excluded directory only when none of the
// later exceptions can reach it. Anchored segments rule out unrelated subtrees. The matcher's `subtree` argument is
// optional in the TS and false when omitted.
func CreateIgnoreMatcher(patterns []IgnorePattern) func(relativeFile string, subtree bool) bool {
	allStrings := true
	for _, pattern := range patterns {
		if pattern.IsInclude {
			allStrings = false
			break
		}
	}
	if allStrings {
		names := make([]string, len(patterns))
		for index, pattern := range patterns {
			names[index] = pattern.Pattern
		}
		matches := CreateGlobMatcher(names)
		return func(relativeFile string, _ bool) bool { return matches(relativeFile) }
	}
	rules := make([]ignoreRule, 0, len(patterns))
	for _, pattern := range patterns {
		source := pattern.Pattern
		if pattern.IsInclude {
			source = pattern.Include
		}
		normalized := normalizeGlob(source)
		entry := ignoreRule{pattern: globOrDescendant(normalized), include: pattern.IsInclude}
		if pattern.IsInclude {
			entry.includeSegments = anchoredSegments(normalized)
		}
		rules = append(rules, entry)
	}
	slices.Reverse(rules)
	return func(relativeFile string, subtree bool) bool {
		var segments []string
		if subtree && relativeFile != "" {
			segments = strings.Split(relativeFile, "/")
		}
		reachableException := false
		for _, entry := range rules {
			if entry.pattern.Test(relativeFile) {
				return !entry.include && !reachableException
			}
			if subtree && entry.include && segmentsReachable(segments, entry.includeSegments) {
				reachableException = true
			}
		}
		return false
	}
}

// segmentsReachable is `segments.every((segment, index) => includeSegments[index]?.test(segment) !== false)`: a
// segment past the anchored ones is not ruled out.
func segmentsReachable(segments []string, includeSegments []*GlobPattern) bool {
	for index, segment := range segments {
		if index < len(includeSegments) && !includeSegments[index].Test(segment) {
			return false
		}
	}
	return true
}
