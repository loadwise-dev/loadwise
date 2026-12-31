package jsre

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/dlclark/regexp2"
)

// reference answers from the regexp2 engine alone, with every offset read from a table of character starts.
type reference struct {
	pattern *Regexp
	text    string
	runes   []rune
	starts  []int
}

func referenceOf(pattern *Regexp, text string) reference {
	var starts []int
	for offset := range text {
		starts = append(starts, offset)
	}
	return reference{pattern: pattern, text: text, runes: []rune(text), starts: append(starts, len(text))}
}

type span struct {
	start, end int
	groups     []string
}

func spanOf(match *Match) *span {
	if match == nil {
		return nil
	}
	return &span{start: match.Index, end: match.End(), groups: match.Groups}
}

// from is the first match at or after the byte offset.
func (r reference) from(byteOffset int) *span {
	if byteOffset > len(r.text) {
		return nil
	}
	engine, characters := r.pattern.engineFor(r.text), r.pattern.engineInput(r.text, r.runes)
	found := checkedMatch(func() (*regexp2.Match, error) {
		return engine.FindRunesMatchStartingAt(characters, sort.SearchInts(r.starts, byteOffset))
	})
	if found == nil {
		return nil
	}
	result := &span{start: r.starts[found.Index], end: r.starts[found.Index+found.Length]}
	for _, group := range found.Groups() {
		captured := ""
		if len(group.Captures) > 0 {
			captured = r.text[r.starts[group.Index]:r.starts[group.Index+group.Length]]
		}
		result.groups = append(result.groups, captured)
	}
	return result
}

func (r reference) all() []*span {
	var spans []*span
	engine := r.pattern.engineFor(r.text)
	characters := r.pattern.engineInput(r.text, r.runes)
	next := func() (*regexp2.Match, error) { return engine.FindRunesMatch(characters) }
	for found := checkedMatch(next); found != nil; found = checkedMatch(next) {
		previous := found
		next = func() (*regexp2.Match, error) { return engine.FindNextMatch(previous) }
		result := &span{start: r.starts[found.Index], end: r.starts[found.Index+found.Length]}
		for _, group := range found.Groups() {
			captured := ""
			if len(group.Captures) > 0 {
				captured = r.text[r.starts[group.Index]:r.starts[group.Index+group.Length]]
			}
			result.groups = append(result.groups, captured)
		}
		spans = append(spans, result)
	}
	return spans
}

// Every exported function against the reference, on valid text and on text with stray bytes.
func TestPositionsOnAnyBytes(t *testing.T) {
	patterns := [][2]string{
		{`ab`, "g"}, {`\W?ab\W?`, "g"}, {`(.)(a)`, "g"}, {`(?<=(\W*))b+`, "g"}, {`a(?=(.\s*))`, "g"},
		{`(?<letter>é|b)|(�+)`, "g"}, {`\bab\b`, "g"}, {`a*`, "g"}, {`$|x`, "g"}, {`^\s*ab`, ""}, {`^(?:ab|é)(.)`, ""},
		{`^\.ab`, "i"}, {`^ab`, "gm"}, {`\s*[,;]\s*`, ""}, {`\r?\n`, ""}, {`k(s)`, "gi"}, {`^k`, "i"},
	}
	pieces := []string{"a", "b", "A", "B", "x", "k", "s", ".", ",", " ", "\n", "\r", "é", "中", "😀", "�",
		"\u212a", "\u0130", "\u00a0", "\ufeff", "\xff", "\x80", "\xc3", "\xe2\x82", "\xf0\x9f\x98", "ab"}
	random := rand.New(rand.NewPCG(3, 5))
	for _, source := range patterns {
		pattern := MustCompile(source[0], source[1])
		for range 1500 {
			var builder strings.Builder
			for range random.IntN(10) {
				builder.WriteString(pieces[random.IntN(len(pieces))])
			}
			checkPositions(t, pattern, builder.String())
			if t.Failed() {
				t.Fatalf("pattern /%s/%s", source[0], source[1])
			}
		}
	}
}

func checkPositions(t *testing.T, pattern *Regexp, text string) {
	t.Helper()
	want := referenceOf(pattern, text)
	equal := func(name string, got, expected any) {
		if !reflect.DeepEqual(got, expected) {
			t.Errorf("%s on %q = %v, want %v", name, text, describe(got), describe(expected))
		}
	}
	first := want.from(0)
	equal("Test", pattern.Test(text), first != nil)
	equal("Exec", spanOf(pattern.Exec(text)), first)
	input := NewInput(text)
	for offset := 0; offset <= len(text)+1; offset++ {
		equal("ExecFrom", spanOf(pattern.ExecFrom(text, offset)), want.from(offset))
		equal("ExecInput", spanOf(pattern.ExecInput(input, offset)), want.from(offset))
	}
	every := want.all()
	var got []*span
	for _, match := range pattern.All(text) {
		got = append(got, spanOf(match))
	}
	equal("All", got, every)

	replaced := every
	if !pattern.global && len(every) > 1 {
		replaced = every[:1]
	}
	var expected strings.Builder
	position := 0
	for _, match := range replaced {
		expected.WriteString(text[position:match.start] + "-")
		position = match.end
	}
	expected.WriteString(text[position:])
	equal("Replace", pattern.Replace(text, func(*Match) string { return "-" }), expected.String())

	// Split takes patterns without captures.
	if len(every) > 0 && len(every[0].groups) > 1 {
		return
	}
	if text == "" && first != nil {
		equal("Split", pattern.Split(text), []string{})
		return
	}
	var parts []string
	position = 0
	for _, match := range every {
		if match.start == match.end && (match.start == position || match.start >= len(text)) {
			continue
		}
		parts = append(parts, text[position:match.start])
		position = match.end
	}
	parts = append(parts, text[position:])
	equal("Split", slices.Clip(pattern.Split(text)), slices.Clip(parts))
}

func describe(value any) any {
	if match, ok := value.(*span); ok && match != nil {
		return *match
	}
	return value
}

func TestAnchoring(t *testing.T) {
	cases := []struct {
		pattern, flags string
		anchored       bool
		literals       []string
	}{
		{`^\.([\w-]*)`, "", true, []string{"."}},
		{`^\s*(?:select|with)\b`, "i", true, []string{"select", "with"}},
		{`^from\s+x`, "i", true, []string{"from"}},
		{`^abc?`, "", true, []string{"ab"}},
		{`^ab|^cd`, "", true, []string{"ab", "cd"}},
		{`^ab|cd`, "", false, nil},
		{`^ab`, "m", false, nil},
		{`ab^`, "", false, nil},
		{`^(?:ab)?c`, "", true, nil},
		{`^(?:ab|\d)c`, "", true, nil},
		{`^[ab]c`, "", true, nil},
		{`^ab|^\d`, "", true, nil},
		{`^\s* x`, "", true, nil},
	}
	for _, c := range cases {
		anchored, head := anchoring(c.pattern, c.flags)
		var literals []string
		for _, alternative := range head {
			literals = append(literals, alternative.literal)
		}
		if anchored != c.anchored || !reflect.DeepEqual(literals, c.literals) {
			t.Errorf("/%s/%s: anchored %v head %q, want %v %q", c.pattern, c.flags, anchored, literals, c.anchored, c.literals)
		}
	}
}

// A loop over the tails of a text must not read each tail to its end; quadratic here takes minutes.
func TestAnchoredPatternOnEveryTail(t *testing.T) {
	text := strings.Repeat("x = 1;\n", 200_000) + "from table select"
	for _, source := range []string{`^from\s+\w+`, `^\s*(?:select|with)\b`, `^\s*,`} {
		pattern := MustCompile(source, "i")
		for offset := 0; offset < len(text)-20; offset++ {
			if pattern.Test(text[offset:]) || pattern.Exec(text[offset:]) != nil || pattern.ExecFrom(text, offset+1) != nil {
				t.Fatalf("/%s matched at %d", source, offset)
			}
		}
	}
}
