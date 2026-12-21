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
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// Regexp is a compiled JavaScript regular expression. It is safe for concurrent use.
type Regexp struct {
	source string
	inner  *regexp2.Regexp
	global bool
	// filter is nil when the pattern guarantees no literal.
	filter *prefilter
}

// MustCompile compiles `/pattern/flags`. The flags i, m, s and u change matching; g only changes Replace; y is
// accepted and ignored, so a sticky pattern must be anchored by the caller.
func MustCompile(pattern string, flags string) *Regexp {
	compiled, err := compile(pattern, flags)
	if err != nil {
		panic(err)
	}
	compiledPatterns.LoadOrStore(flags+"/"+pattern, compiled)
	return compiled
}

// compiledPatterns holds every MustCompile pattern once, for the tests that compare the prefilter with the regexp2
// engine over all of the engine's patterns. Those are fixed program text, so the table stays small.
var compiledPatterns sync.Map // "flags/pattern" -> *Regexp

// impossible reports that the prefilter rules out any match in text.
func (r *Regexp) impossible(text string) bool {
	if r.filter == nil {
		return false
	}
	possible, _ := r.filter.verdict(text)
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
	return compile(pattern, flags)
}

func validFlags(flags string) bool {
	for index, flag := range flags {
		if !strings.ContainsRune(javaScriptFlags, flag) || strings.ContainsRune(flags[:index], flag) {
			return false
		}
	}
	return !(strings.Contains(flags, "u") && strings.Contains(flags, "v"))
}

func compile(pattern string, flags string) (*Regexp, error) {
	options := regexp2.RegexOptions(regexp2.ECMAScript)
	if strings.Contains(flags, "u") {
		options |= regexp2.Unicode
	}
	if strings.Contains(flags, "i") {
		options |= regexp2.IgnoreCase
	}
	multiline := strings.Contains(flags, "m")
	if multiline {
		options |= regexp2.Multiline
	}
	dotAll := strings.Contains(flags, "s")
	if dotAll {
		options |= regexp2.Singleline
	}
	inner, err := regexp2.Compile(withJavaScriptLines(pattern, dotAll, multiline), options)
	if err != nil {
		return nil, err
	}
	return &Regexp{
		source: pattern,
		inner:  inner,
		global: strings.Contains(flags, "g"),
		filter: newPrefilter(pattern, flags),
	}, nil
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

// withJavaScriptLines replaces what depends on JavaScript's line terminators and is neither escaped nor inside a
// character class: every `.` that stands for "any character" (without the s flag) and every `^` and `$` (with the
// m flag).
func withJavaScriptLines(pattern string, dotAll bool, multiline bool) string {
	var translated strings.Builder
	inClass := false
	for index := 0; index < len(pattern); index++ {
		character := pattern[index]
		switch {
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
}

// Group returns a capture group by number, with false when it did not take part in the match (undefined).
func (m *Match) Group(number int) (string, bool) {
	if number >= len(m.Groups) {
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
	return m.Index + len(m.Groups[0])
}

// A boolean match never returns a capture that could outlive the call. Reuse its
// decoded input, but don't keep buffers for unusually large source files.
const maxPooledTextBytes = 64 << 10

var matchBuffers = sync.Pool{New: func() any { return new([]rune) }}

// Test is `pattern.test(text)` for a pattern without the g flag (a g pattern's lastIndex is not modelled).
func (r *Regexp) Test(text string) bool {
	if r.filter != nil {
		if possible, decided := r.filter.verdict(text); decided {
			return possible
		}
	}
	return r.testWithoutFilter(text)
}

func (r *Regexp) testWithoutFilter(text string) bool {
	if len(text) > maxPooledTextBytes {
		matched, _ := r.inner.MatchString(text)
		return matched
	}
	buffer := matchBuffers.Get().(*[]rune)
	if cap(*buffer) < len(text) {
		*buffer = make([]rune, 0, len(text))
	}
	runes := (*buffer)[:0]
	for _, character := range text {
		runes = append(runes, character)
	}
	matched, _ := r.inner.MatchRunes(runes)
	matchBuffers.Put(buffer)
	return matched
}

// Exec is `pattern.exec(text)` from the start of the text; nil when there is no match.
func (r *Regexp) Exec(text string) *Match {
	return r.ExecFrom(text, 0)
}

// Input is a text decoded once for a caller that matches it from many offsets: ExecFrom decodes the whole text on
// every call, which is quadratic in such a loop. It is not changed after NewInput.
type Input struct {
	text  string
	runes []rune
	// starts holds the byte offset of each rune; nil for ASCII text, where the two counts agree.
	starts []int
}

// NewInput prepares text for ExecInput.
func NewInput(text string) *Input {
	input := &Input{text: text, runes: []rune(text)}
	if len(input.runes) != len(text) {
		input.starts = make([]int, 0, len(input.runes))
		for offset := range text {
			input.starts = append(input.starts, offset)
		}
	}
	return input
}

// ExecInput is ExecFrom over a prepared text. It skips the literal prefilter, which reads the whole text.
func (r *Regexp) ExecInput(input *Input, byteOffset int) *Match {
	from := byteOffset
	if input.starts != nil {
		from, _ = slices.BinarySearch(input.starts, byteOffset)
	}
	found, _ := r.inner.FindRunesMatchStartingAt(input.runes, from)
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
	return matchOf(index, found)
}

// ExecFrom is `pattern.exec(text)` with lastIndex at a byte offset.
func (r *Regexp) ExecFrom(text string, byteOffset int) *Match {
	if r.impossible(text) {
		return nil
	}
	runes := []rune(text)
	found, _ := r.inner.FindRunesMatchStartingAt(runes, utf8.RuneCountInString(text[:byteOffset]))
	if found == nil {
		return nil
	}
	return matchOf(byteLength(runes[:found.Index]), found)
}

func byteLength(runes []rune) int {
	size := 0
	for _, character := range runes {
		size += utf8.RuneLen(character)
	}
	return size
}

func matchOf(byteOffset int, found *regexp2.Match) *Match {
	groups := found.Groups()
	match := &Match{
		Index:   byteOffset,
		Groups:  make([]string, len(groups)),
		Matched: make([]bool, len(groups)),
	}
	for number, group := range groups {
		match.Matched[number] = len(group.Captures) > 0
		if match.Matched[number] {
			match.Groups[number] = group.String()
		}
		// An unnamed group is named by its number.
		if group.Name != strconv.Itoa(number) {
			if match.named == nil {
				match.named = map[string]int{}
			}
			match.named[group.Name] = number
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
	found, _ := r.inner.FindRunesMatch(runes)
	// Matches advance in rune order. Recounting the entire prefix for each line makes large splits quadratic.
	runeOffset, byteOffset := 0, 0
	for found != nil {
		byteOffset += byteLength(runes[runeOffset:found.Index])
		runeOffset = found.Index
		matches = append(matches, matchOf(byteOffset, found))
		found, _ = r.inner.FindNextMatch(found)
	}
	return matches
}

// Replace is `text.replace(pattern, replacer)`: every match for a g pattern, otherwise the first. The replacer gets
// the match and returns the replacement text literally (no `$1` expansion; build it from match.Groups).
func (r *Regexp) Replace(text string, replacer func(match *Match) string) string {
	matches := r.All(text)
	if !r.global && len(matches) > 1 {
		matches = matches[:1]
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

// Split is `text.split(pattern)` for a pattern without capture groups.
func (r *Regexp) Split(text string) []string {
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
