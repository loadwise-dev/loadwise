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
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// Regexp is a compiled JavaScript regular expression. It is safe for concurrent use.
type Regexp struct {
	source string
	inner  *regexp2.Regexp
	global bool
}

// MustCompile compiles `/pattern/flags`. The flags i, m, s and u change matching; g only changes Replace; y is
// accepted and ignored, so a sticky pattern must be anchored by the caller.
func MustCompile(pattern string, flags string) *Regexp {
	options := regexp2.RegexOptions(regexp2.ECMAScript)
	if strings.Contains(flags, "u") {
		options |= regexp2.Unicode
	}
	if strings.Contains(flags, "i") {
		options |= regexp2.IgnoreCase
	}
	if strings.Contains(flags, "m") {
		options |= regexp2.Multiline
	}
	translated := pattern
	if strings.Contains(flags, "s") {
		options |= regexp2.Singleline
	} else {
		translated = withJavaScriptDot(pattern)
	}
	return &Regexp{source: pattern, inner: regexp2.MustCompile(translated, options), global: strings.Contains(flags, "g")}
}

// javaScriptDot is what `.` matches in JavaScript without the s flag: anything but the four line terminators. The
// regexp2 engine stops at \n only.
const javaScriptDot = `[^\n\r\u2028\u2029]`

// withJavaScriptDot replaces every `.` that stands for "any character": one that is neither escaped nor inside a
// character class.
func withJavaScriptDot(pattern string) string {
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
		case character == '.' && !inClass:
			translated.WriteString(javaScriptDot)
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

// Test is `pattern.test(text)` for a pattern without the g flag (a g pattern's lastIndex is not modelled).
func (r *Regexp) Test(text string) bool {
	matched, _ := r.inner.MatchString(text)
	return matched
}

// Exec is `pattern.exec(text)` from the start of the text; nil when there is no match.
func (r *Regexp) Exec(text string) *Match {
	return r.ExecFrom(text, 0)
}

// ExecFrom is `pattern.exec(text)` with lastIndex at a byte offset.
func (r *Regexp) ExecFrom(text string, byteOffset int) *Match {
	runes := []rune(text)
	found, _ := r.inner.FindRunesMatchStartingAt(runes, utf8.RuneCountInString(text[:byteOffset]))
	if found == nil {
		return nil
	}
	return matchOf(runes, found)
}

func matchOf(runes []rune, found *regexp2.Match) *Match {
	groups := found.Groups()
	match := &Match{
		Index:   len(string(runes[:found.Index])),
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
	runes := []rune(text)
	var matches []*Match
	found, _ := r.inner.FindRunesMatch(runes)
	for found != nil {
		matches = append(matches, matchOf(runes, found))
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
