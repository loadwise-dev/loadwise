// Package jsre runs JavaScript regular expressions with JavaScript semantics. Go's regexp package is RE2: it has no
// lookaround or backreferences, its \s, \d, \w and \b know ASCII only where JavaScript's \s covers Unicode spaces, and
// its `.` stops only at \n. A pattern copied from the TypeScript source into Go's regexp can therefore match
// differently on rare input. Patterns compiled here are the TypeScript pattern text unchanged.
//
// Known difference: with the i flag, two non-ASCII characters fold onto ASCII letters here and not in JavaScript
// without the u flag (U+212A KELVIN SIGN onto k, U+017F LONG S onto s).
//
// Use Go's regexp only for a pattern that uses none of the above (or spells its classes out), and say so in a comment.
// Offsets are byte offsets into the UTF-8 text, as everywhere in the engine.
package jsre

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
	"github.com/dlclark/regexp2/syntax"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// Regexp is a compiled JavaScript regular expression. It is safe for concurrent use.
type Regexp struct {
	source string
	flags  string
	global bool
	// ignoreCase and unicode are the i and u flags. See engineInput.
	ignoreCase bool
	unicode    bool
	// hasBoundaries: the pattern has `\b` or `\B`. See engineFor.
	hasBoundaries bool

	// The engine has thousands of patterns in package variables and a scan uses a part of them, so each is worked out
	// when it is first needed: what the pattern says about its text by literals, and the programs that match it.
	literalsOnce sync.Once
	lazyLiterals literals
	program      program
	// boundaryProgram is the pattern with `\b` and `\B` spelled out for JavaScript's ASCII word characters.
	boundaryProgram program
}

// literals is what a match needs the text to contain.
type literals struct {
	// filter is nil when the pattern guarantees no literal.
	filter *prefilter
	// anchored: every match starts at the start of the text. head is then nil when no literal has to be there.
	anchored bool
	head     []headAlternative
}

// program is a regexp2 program compiled on first use.
type program struct {
	once  sync.Once
	regex *regexp2.Regexp
	named map[string]int
	err   error
}

// MustCompile compiles `/pattern/flags`. The flags i, m, s and u change matching; g only changes Replace; y is
// accepted and ignored, so a sticky pattern must be anchored by the caller. The pattern is compiled when it is first
// matched, and that match panics when it is not valid: TestEveryPatternCompiles finds such a pattern in a package
// variable before a scan does.
func MustCompile(pattern string, flags string) *Regexp {
	compiled := newRegexp(pattern, flags)
	if compiledPatterns != nil {
		compiledPatterns.LoadOrStore(flags+"/"+pattern, compiled)
	}
	return compiled
}

// Only the differential tests collect patterns. Production also compiles patterns
// from source identifiers, which should be released along with their callers.
var compiledPatterns *sync.Map // "flags/pattern" -> *Regexp

// impossible reports that the start of the text or the prefilter rules out any match in text.
func (r *Regexp) impossible(text string) bool {
	if !r.possibleAtStart(text) {
		return true
	}
	filter := r.literals().filter
	if filter == nil {
		return false
	}
	possible, _ := filter.verdict(text)
	return !possible
}

// javaScriptFlags are the flags `new RegExp` accepts.
const javaScriptFlags = "dgimsuvy"

// Compile is `new RegExp(pattern, flags)` inside a try/catch: the error stands for the SyntaxError. Flags are
// checked as JavaScript checks them (known letters, none twice, not u and v together). The pattern is checked by
// the regexp2 engine, which accepts and rejects a few rare patterns differently from V8 (the set syntax of the v
// flag, some named back-reference forms).
func Compile(pattern string, flags string) (*Regexp, error) {
	if !validFlags(flags) {
		return nil, errors.New("Invalid flags supplied to RegExp constructor '" + flags + "'")
	}
	compiled := newRegexp(pattern, flags)
	if _, err := compiled.compiled(false); err != nil {
		return nil, err
	}
	return compiled, nil
}

func validFlags(flags string) bool {
	for index, flag := range flags {
		if !strings.ContainsRune(javaScriptFlags, flag) || strings.ContainsRune(flags[:index], flag) {
			return false
		}
	}
	return !(strings.Contains(flags, "u") && strings.Contains(flags, "v"))
}

const matchTimeout = 2 * time.Second

func newRegexp(pattern string, flags string) *Regexp {
	return &Regexp{
		source:        pattern,
		flags:         flags,
		global:        strings.Contains(flags, "g"),
		ignoreCase:    strings.Contains(flags, "i"),
		unicode:       strings.Contains(flags, "u"),
		hasBoundaries: strings.Contains(pattern, `\b`) || strings.Contains(pattern, `\B`),
	}
}

func (r *Regexp) literals() *literals {
	r.literalsOnce.Do(func() {
		r.lazyLiterals.filter = newPrefilter(r.source, r.flags)
		r.lazyLiterals.anchored, r.lazyLiterals.head = anchoring(r.source, r.flags)
	})
	return &r.lazyLiterals
}

// compiled is the pattern's program, with `\b` and `\B` spelled out for asciiBoundaries.
func (r *Regexp) compiled(asciiBoundaries bool) (*program, error) {
	wanted := &r.program
	if asciiBoundaries {
		wanted = &r.boundaryProgram
	}
	wanted.once.Do(func() { wanted.compile(r, asciiBoundaries) })
	return wanted, wanted.err
}

func (r *Regexp) mustCompiled(asciiBoundaries bool) *program {
	compiled, err := r.compiled(asciiBoundaries)
	if err != nil {
		panic(err)
	}
	return compiled
}

func (p *program) compile(r *Regexp, asciiBoundaries bool) {
	options := regexp2.RegexOptions(regexp2.ECMAScript)
	if r.unicode {
		options |= regexp2.Unicode
	}
	if r.ignoreCase {
		options |= regexp2.IgnoreCase
	}
	multiline := strings.Contains(r.flags, "m")
	if multiline {
		options |= regexp2.Multiline
	}
	dotAll := strings.Contains(r.flags, "s")
	if dotAll {
		options |= regexp2.Singleline
	}
	p.regex, p.err = regexp2.Compile(withJavaScriptLines(r.source, dotAll, multiline, asciiBoundaries), options)
	if p.err != nil {
		return
	}
	p.regex.MatchTimeout = matchTimeout
	p.named = namedGroups(r.source, p.regex)
}

// The engine gives unnamed groups numeric names. Resolve the other names
// once and share the read-only lookup across matches of this pattern.
func namedGroups(pattern string, inner *regexp2.Regexp) map[string]int {
	if !strings.Contains(pattern, "(?<") && !strings.Contains(pattern, "(?'") {
		return nil
	}
	var names map[string]int
	for number := range inner.GetGroupNumbers() {
		name := inner.GroupNameFromNumber(number)
		if name != strconv.Itoa(number) {
			if names == nil {
				names = make(map[string]int)
			}
			names[name] = number
		}
	}
	return names
}

// engineFor picks the engine for a text. The regexp2 `\b` counts every Unicode letter, mark and digit as a word
// character, where JavaScript counts ASCII ones only: `\bhref` matches in `éhref`. The two agree on a text without such
// a character, which is nearly every text, so only the others pay for the slower spelled-out pattern.
func (r *Regexp) engineFor(text string) *regexp2.Regexp {
	return r.mustCompiled(r.hasBoundaries && hasNonASCIIWordCharacter(text)).regex
}

func hasNonASCIIWordCharacter(text string) bool {
	for index := 0; index < len(text); {
		if text[index] < utf8.RuneSelf {
			index++
			continue
		}
		character, size := utf8.DecodeRuneInString(text[index:])
		if syntax.IsWordChar(character) {
			return true
		}
		index += size
	}
	return false
}

// The two characters outside ASCII that the regexp2 engine lowercases to an ASCII letter (i and k).
const (
	dottedCapitalI = '\u0130'
	kelvinSign     = '\u212A'
)

// Letters next to the two above that fold to no ASCII letter.
const (
	dotlessSmallI = '\u0131'
	alefSymbol    = '\u2135'
)

// engineInput is the text as the engine reads it. Under the i flag JavaScript never folds a character outside ASCII
// onto an ASCII one (with the u flag, only the Kelvin sign), so `/[a-z]/i` does not match the Turkish capital dotted i.
// Characters are replaced one for one, so offsets hold; captures are read from the characters themselves.
func (r *Regexp) engineInput(text string, characters []rune) []rune {
	hasDottedI := r.ignoreCase && strings.ContainsRune(text, dottedCapitalI)
	hasKelvin := r.ignoreCase && !r.unicode && strings.ContainsRune(text, kelvinSign)
	if !hasDottedI && !hasKelvin {
		return characters
	}
	return foldedRunes(characters, hasKelvin)
}

func foldedRunes(characters []rune, foldKelvin bool) []rune {
	input := slices.Clone(characters)
	for index, character := range input {
		if character == dottedCapitalI {
			input[index] = dotlessSmallI
		} else if character == kelvinSign && foldKelvin {
			input[index] = alefSymbol
		}
	}
	return input
}

// javaScriptDot is what `.` matches in JavaScript without the s flag: anything but the four line terminators. The
// regexp2 engine stops at \n only.
const javaScriptDot = `[^\n\r\u2028\u2029]`

// javaScriptLineStart and javaScriptLineEnd are `^` and `$` under the m flag: after or before any of the four line
// terminators, or at the edge of the text. The regexp2 engine knows \n only, so `$` would not match before the \r of
// a CRLF line end.
const (
	javaScriptLineStart = `(?<=[\n\r\u2028\u2029]|(?<![\s\S]))`
	javaScriptLineEnd   = `(?=[\n\r\u2028\u2029]|(?![\s\S]))`
)

// asciiWordBoundary and asciiNoWordBoundary are `\b` and `\B` with ASCII word characters.
const (
	asciiWordBoundary   = `(?:(?<=[A-Za-z0-9_])(?![A-Za-z0-9_])|(?<![A-Za-z0-9_])(?=[A-Za-z0-9_]))`
	asciiNoWordBoundary = `(?:(?<=[A-Za-z0-9_])(?=[A-Za-z0-9_])|(?<![A-Za-z0-9_])(?![A-Za-z0-9_]))`
)

// withJavaScriptLines replaces what depends on JavaScript's line terminators and is neither escaped nor inside a
// character class: every `.` that stands for "any character" (without the s flag) and every `^` and `$` (with the
// m flag). With asciiBoundaries it also spells out `\b` and `\B`.
func withJavaScriptLines(pattern string, dotAll bool, multiline bool, asciiBoundaries bool) string {
	var translated strings.Builder
	inClass := false
	for index := 0; index < len(pattern); index++ {
		character := pattern[index]
		switch {
		case asciiBoundaries && !inClass && strings.HasPrefix(pattern[index:], `\b`):
			translated.WriteString(asciiWordBoundary)
			index++
		case asciiBoundaries && !inClass && strings.HasPrefix(pattern[index:], `\B`):
			translated.WriteString(asciiNoWordBoundary)
			index++
		case character == '\\' && index+1 < len(pattern):
			translated.WriteByte(character)
			index++
			translated.WriteByte(pattern[index])
		case character == '[':
			inClass = true
			translated.WriteByte(character)
		case character == ']':
			inClass = false
			translated.WriteByte(character)
		case character == '.' && !inClass && !dotAll:
			translated.WriteString(javaScriptDot)
		case character == '^' && !inClass && multiline:
			translated.WriteString(javaScriptLineStart)
		case character == '$' && !inClass && multiline:
			translated.WriteString(javaScriptLineEnd)
		default:
			translated.WriteByte(character)
		}
	}
	return translated.String()
}

// Match is one match: `match[0]`, its groups and `match.index`.
type Match struct {
	// Index is the byte offset of the match in the text.
	Index int
	// Groups holds the whole match at 0 and the capture groups after it. Matched reports which groups took part:
	// an unmatched group is "" here and undefined in JavaScript.
	Groups  []string
	Matched []bool
	named   map[string]int
	end     int
}

// Group returns a capture group by number, with false when it did not take part in the match (undefined).
func (m *Match) Group(number int) (string, bool) {
	if number < 0 || number >= len(m.Groups) {
		return "", false
	}
	return m.Groups[number], m.Matched[number]
}

// Named returns `match.groups.name`.
func (m *Match) Named(name string) (string, bool) {
	number, ok := m.named[name]
	if !ok {
		return "", false
	}
	return m.Group(number)
}

// End is the byte offset just past the match.
func (m *Match) End() int {
	return m.end
}

// A boolean match never returns a capture that could outlive the call. Reuse its
// decoded input, but don't keep buffers for unusually large source files.
const maxPooledTextBytes = 64 << 10

var matchBuffers = sync.Pool{New: func() any { return new([]rune) }}

// Test is `pattern.test(text)` for a pattern without the g flag (a g pattern's lastIndex is not modelled).
func (r *Regexp) Test(text string) bool {
	// Before the prefilter, which reads the whole text.
	if !r.possibleAtStart(text) {
		return false
	}
	if filter := r.literals().filter; filter != nil {
		if possible, decided := filter.verdict(text); decided {
			return possible
		}
	}
	return r.testWithoutFilter(text)
}

func (r *Regexp) testWithoutFilter(text string) bool {
	if len(text) > maxPooledTextBytes {
		engine, characters := r.engineFor(text), r.engineInput(text, []rune(text))
		return checkedMatch(func() (bool, error) { return engine.MatchRunes(characters) })
	}
	buffer := matchBuffers.Get().(*[]rune)
	if cap(*buffer) < len(text) {
		*buffer = make([]rune, 0, len(text))
	}
	runes := (*buffer)[:0]
	for _, character := range text {
		runes = append(runes, character)
	}
	engine, characters := r.engineFor(text), r.engineInput(text, runes)
	matched := checkedMatch(func() (bool, error) { return engine.MatchRunes(characters) })
	matchBuffers.Put(buffer)
	return matched
}

// Exec is `pattern.exec(text)` from the start of the text; nil when there is no match.
func (r *Regexp) Exec(text string) *Match {
	return r.ExecFrom(text, 0)
}

// Input is a text decoded once for a caller that matches it from many offsets: ExecFrom decodes and inspects the whole
// text on every call, which is quadratic in such a loop. It is not changed after NewInput.
type Input struct {
	text  string
	runes []rune
	// starts holds the byte offset of each character; nil for ASCII text, where the two counts agree.
	starts []int
	// Tails starting before this byte contain a non-ASCII word character.
	asciiBoundaryEnd int
	// Only inputs containing special letters need alternate views under i or iu.
	folded, unicodeFolded func() []rune
}

// NewInput prepares text for ExecInput.
func NewInput(text string) *Input {
	input := &Input{text: text, runes: []rune(text)}
	if len(input.runes) != len(text) {
		input.starts = make([]int, 0, len(input.runes))
		hasDottedI, hasKelvin := false, false
		for offset, character := range text {
			input.starts = append(input.starts, offset)
			if character >= utf8.RuneSelf && syntax.IsWordChar(character) {
				input.asciiBoundaryEnd = offset + 1
			}
			hasDottedI = hasDottedI || character == dottedCapitalI
			hasKelvin = hasKelvin || character == kelvinSign
		}
		original := input.runes
		if hasDottedI {
			input.unicodeFolded = sync.OnceValue(func() []rune { return foldedRunes(original, false) })
			input.folded = input.unicodeFolded
		}
		if hasKelvin {
			input.folded = sync.OnceValue(func() []rune { return foldedRunes(original, true) })
		}
	}
	return input
}

// prepared selects the same engine and characters as engineFor and engineInput
// without scanning or copying the remaining text at every offset.
func (r *Regexp) prepared(input *Input, start int) (*regexp2.Regexp, []rune) {
	engine := r.mustCompiled(r.hasBoundaries && start < input.asciiBoundaryEnd).regex
	fold := input.folded
	if r.unicode {
		fold = input.unicodeFolded
	}
	if r.ignoreCase && fold != nil {
		return engine, fold()
	}
	return engine, input.runes
}

// Fail the scan instead of reporting an incomplete search as a non-match.
// regexp2 includes the entire source in timeout errors, so never forward them.
// Its clock ticks in a goroutine: on a starved machine it can lag and then jump past a new deadline, so a timeout
// counts only when it repeats.
func checkedMatch[T bool | *regexp2.Match](find func() (T, error)) T {
	match, err := find()
	if err != nil {
		match, err = find()
	}
	if err != nil {
		panic("JavaScript regular expression match failed or timed out")
	}
	return match
}

// ExecInput is ExecFrom over a prepared text. It skips the literal prefilter, which reads the whole text.
func (r *Regexp) ExecInput(input *Input, byteOffset int) *Match {
	if r.cannotStartAt(input.text, byteOffset) || !r.possibleAtStart(input.text) {
		return nil
	}
	engine, characters := r.prepared(input, 0)
	from := byteOffset
	if input.starts != nil {
		from, _ = slices.BinarySearch(input.starts, byteOffset)
	}
	found := checkedMatch(func() (*regexp2.Match, error) { return engine.FindRunesMatchStartingAt(characters, from) })
	if found == nil {
		return nil
	}
	index := found.Index
	if input.starts != nil {
		index = len(input.text)
		if found.Index < len(input.starts) {
			index = input.starts[found.Index]
		}
	}
	return r.matchOf(index, input.text, len(input.runes), found)
}

// ExecFrom is `pattern.exec(text)` with lastIndex at a byte offset. An offset inside a character stands for the next
// one.
func (r *Regexp) ExecFrom(text string, byteOffset int) *Match {
	if r.cannotStartAt(text, byteOffset) || r.impossible(text) {
		return nil
	}
	runes := []rune(text)
	for byteOffset < len(text) && splitsCharacter(text, byteOffset) {
		byteOffset++
	}
	engine, characters, from := r.engineFor(text), r.engineInput(text, runes), utf8.RuneCountInString(text[:byteOffset])
	found := checkedMatch(func() (*regexp2.Match, error) { return engine.FindRunesMatchStartingAt(characters, from) })
	if found == nil {
		return nil
	}
	return r.matchOf(byteLength(text, found.Index), text, len(runes), found)
}

// cannotStartAt rejects invalid offsets and starts past the only place an anchored pattern matches.
func (r *Regexp) cannotStartAt(text string, byteOffset int) bool {
	return byteOffset < 0 || byteOffset > len(text) || byteOffset > 0 && r.literals().anchored
}

// splitsCharacter reports whether the offset is inside a valid character. A stray continuation byte is a character of
// its own.
func splitsCharacter(text string, byteOffset int) bool {
	if utf8.RuneStart(text[byteOffset]) {
		return false
	}
	for start := byteOffset - 1; start >= max(0, byteOffset-utf8.UTFMax+1); start-- {
		if utf8.RuneStart(text[start]) {
			_, width := utf8.DecodeRuneInString(text[start:])
			return start+width > byteOffset
		}
	}
	return false
}

// byteLength is the length of the first `characters` characters of the text. It is read from the text itself: an
// invalid byte is one character to the engine, which reads it as U+FFFD, and is still one byte long.
func byteLength(text string, characters int) int {
	size := 0
	for ; characters > 0; characters-- {
		if text[size] < utf8.RuneSelf {
			size++
			continue
		}
		_, width := utf8.DecodeRuneInString(text[size:])
		size += width
	}
	return size
}

// byteOffsetOf is the byte offset of character `target`, walking from a character whose offset is known. A lookbehind
// can capture before the match, so it walks both ways.
func byteOffsetOf(text string, target int, character int, offset int) int {
	if target >= character {
		return offset + byteLength(text[offset:], target-character)
	}
	for ; character > target; character-- {
		_, width := utf8.DecodeLastRuneInString(text[:offset])
		offset -= width
	}
	return offset
}

// matchOf slices the match and its captures out of the text, so their lengths are the text's own byte lengths even
// where it is not valid UTF-8.
func (r *Regexp) matchOf(byteOffset int, text string, characterCount int, found *regexp2.Match) *Match {
	offsetOf := func(character int) int {
		// One byte to a character, as in ASCII text.
		if characterCount == len(text) {
			return character
		}
		return byteOffsetOf(text, character, found.Index, byteOffset)
	}
	groups := found.Groups()
	match := &Match{
		Index:   byteOffset,
		Groups:  make([]string, len(groups)),
		Matched: make([]bool, len(groups)),
		named:   r.mustCompiled(false).named,
		end:     offsetOf(found.Index + found.Length),
	}
	for number, group := range groups {
		match.Matched[number] = len(group.Captures) > 0
		if match.Matched[number] {
			start := offsetOf(group.Index)
			match.Groups[number] = text[start : start+byteLength(text[start:], group.Length)]
		}
	}
	return match
}

// All is `[...text.matchAll(pattern)]` for a g pattern: every match, left to right. An empty match advances by one
// character, as JavaScript does.
func (r *Regexp) All(text string) []*Match {
	if r.impossible(text) {
		return nil
	}
	return r.allWithoutFilter(text)
}

func (r *Regexp) allWithoutFilter(text string) []*Match {
	runes := []rune(text)
	var matches []*Match
	engine := r.engineFor(text)
	characters := r.engineInput(text, runes)
	found := checkedMatch(func() (*regexp2.Match, error) { return engine.FindRunesMatch(characters) })
	// Matches advance in rune order. Recounting the entire prefix for each line makes large splits quadratic.
	runeOffset, byteOffset := 0, 0
	for found != nil {
		byteOffset += byteLength(text[byteOffset:], found.Index-runeOffset)
		runeOffset = found.Index
		matches = append(matches, r.matchOf(byteOffset, text, len(runes), found))
		previous := found
		found = checkedMatch(func() (*regexp2.Match, error) { return engine.FindNextMatch(previous) })
	}
	return matches
}

// Replace is `text.replace(pattern, replacer)`: every match for a g pattern, otherwise the first. The replacer gets
// the match and returns the replacement text literally (no `$1` expansion; build it from match.Groups).
func (r *Regexp) Replace(text string, replacer func(match *Match) string) string {
	var matches []*Match
	if r.global {
		matches = r.All(text)
	} else if first := r.Exec(text); first != nil {
		matches = []*Match{first}
	}
	if len(matches) == 0 {
		return text
	}
	var result strings.Builder
	position := 0
	for _, match := range matches {
		result.WriteString(text[position:match.Index])
		result.WriteString(replacer(match))
		position = match.End()
	}
	result.WriteString(text[position:])
	return result.String()
}

// lineBreakSource is the pattern most callers split whole files with.
const lineBreakSource = `\r?\n`

// Split is `text.split(pattern)` for a pattern without capture groups.
func (r *Regexp) Split(text string) []string {
	// The regexp2 engine reads a few megabytes a second, which is too slow for every line of every file.
	if r.source == lineBreakSource {
		return jskit.SplitLines(text)
	}
	if text == "" {
		if r.Test(text) {
			return []string{}
		}
		return []string{""}
	}
	var parts []string
	position := 0
	for _, match := range r.All(text) {
		// JavaScript skips an empty match at the position where the previous piece started, and at the end.
		if len(match.Groups[0]) == 0 && (match.Index == position || match.Index >= len(text)) {
			continue
		}
		parts = append(parts, text[position:match.Index])
		position = match.End()
	}
	return append(parts, text[position:])
}

// String returns the pattern source.
func (r *Regexp) String() string {
	return r.source
}
