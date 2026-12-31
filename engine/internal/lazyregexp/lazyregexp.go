// Package lazyregexp is Go's regexp for patterns in package variables: each is compiled when it is first matched. The
// engine declares thousands and a scan uses a part of them, so compiling all of them made every start slower. Import it
// under the name regexp.
package lazyregexp

import (
	"regexp"
	"sync"
)

// Regexp is a regexp.Regexp that is compiled on first use. It is safe for concurrent use.
type Regexp struct {
	source   string
	once     sync.Once
	compiled *regexp.Regexp
	invalid  error
}

// Compiled is the pattern of somebody who already compiled it, such as a cache.
type Compiled = regexp.Regexp

// Only this package's tests collect patterns: the engine also compiles patterns from source identifiers, which are
// released along with their callers.
var patterns *sync.Map // pattern -> *Regexp

// MustCompile is regexp.MustCompile, except that a pattern that is not valid panics at its first match.
// TestEveryPatternCompiles finds such a pattern in a package variable before a scan does.
func MustCompile(pattern string) *Regexp {
	lazy := &Regexp{source: pattern}
	if patterns != nil {
		patterns.LoadOrStore(pattern, lazy)
	}
	return lazy
}

// QuoteMeta is regexp.QuoteMeta.
func QuoteMeta(text string) string { return regexp.QuoteMeta(text) }

func (r *Regexp) regex() *regexp.Regexp {
	r.once.Do(func() { r.compiled, r.invalid = regexp.Compile(r.source) })
	if r.invalid != nil {
		panic(r.invalid)
	}
	return r.compiled
}

// String returns the pattern.
func (r *Regexp) String() string { return r.source }

func (r *Regexp) MatchString(text string) bool {
	return r.regex().MatchString(text)
}

func (r *Regexp) Match(text []byte) bool {
	return r.regex().Match(text)
}

func (r *Regexp) FindString(text string) string {
	return r.regex().FindString(text)
}

func (r *Regexp) FindStringIndex(text string) []int {
	return r.regex().FindStringIndex(text)
}

func (r *Regexp) FindStringSubmatch(text string) []string {
	return r.regex().FindStringSubmatch(text)
}

func (r *Regexp) FindStringSubmatchIndex(text string) []int {
	return r.regex().FindStringSubmatchIndex(text)
}

func (r *Regexp) FindAllString(text string, limit int) []string {
	return r.regex().FindAllString(text, limit)
}

func (r *Regexp) FindAllStringIndex(text string, limit int) [][]int {
	return r.regex().FindAllStringIndex(text, limit)
}

func (r *Regexp) FindAllStringSubmatch(text string, limit int) [][]string {
	return r.regex().FindAllStringSubmatch(text, limit)
}

func (r *Regexp) FindAllStringSubmatchIndex(text string, limit int) [][]int {
	return r.regex().FindAllStringSubmatchIndex(text, limit)
}

func (r *Regexp) ReplaceAllString(text, template string) string {
	return r.regex().ReplaceAllString(text, template)
}

func (r *Regexp) ReplaceAllLiteralString(text, replacement string) string {
	return r.regex().ReplaceAllLiteralString(text, replacement)
}

func (r *Regexp) ReplaceAllStringFunc(text string, replace func(string) string) string {
	return r.regex().ReplaceAllStringFunc(text, replace)
}

func (r *Regexp) Split(text string, limit int) []string {
	return r.regex().Split(text, limit)
}

func (r *Regexp) Find(text []byte) []byte {
	return r.regex().Find(text)
}

func (r *Regexp) FindIndex(text []byte) []int {
	return r.regex().FindIndex(text)
}

func (r *Regexp) FindSubmatch(text []byte) [][]byte {
	return r.regex().FindSubmatch(text)
}

func (r *Regexp) FindSubmatchIndex(text []byte) []int {
	return r.regex().FindSubmatchIndex(text)
}

func (r *Regexp) FindAll(text []byte, limit int) [][]byte {
	return r.regex().FindAll(text, limit)
}

func (r *Regexp) FindAllIndex(text []byte, limit int) [][]int {
	return r.regex().FindAllIndex(text, limit)
}

func (r *Regexp) FindAllSubmatch(text []byte, limit int) [][][]byte {
	return r.regex().FindAllSubmatch(text, limit)
}

func (r *Regexp) FindAllSubmatchIndex(text []byte, limit int) [][]int {
	return r.regex().FindAllSubmatchIndex(text, limit)
}

func (r *Regexp) ReplaceAll(text, template []byte) []byte {
	return r.regex().ReplaceAll(text, template)
}

func (r *Regexp) ReplaceAllLiteral(text, replacement []byte) []byte {
	return r.regex().ReplaceAllLiteral(text, replacement)
}

func (r *Regexp) ReplaceAllFunc(text []byte, replace func([]byte) []byte) []byte {
	return r.regex().ReplaceAllFunc(text, replace)
}

func (r *Regexp) NumSubexp() int {
	return r.regex().NumSubexp()
}

func (r *Regexp) SubexpNames() []string {
	return r.regex().SubexpNames()
}

func (r *Regexp) SubexpIndex(name string) int {
	return r.regex().SubexpIndex(name)
}
