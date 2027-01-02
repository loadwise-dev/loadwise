package jsre

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMatchBudget(t *testing.T) {
	pattern := MustCompile(`\bname`, "")
	for _, text := range []string{"name", "éname"} {
		if budget := pattern.engineFor(text).MatchTimeout; budget <= 0 || budget > 2*time.Second {
			t.Fatalf("unexpected match budget for %q: %v", text, budget)
		}
	}
}

func TestMatchFailureOmitsSource(t *testing.T) {
	defer func() {
		if failure := recover(); failure != "JavaScript regular expression match failed or timed out" {
			t.Fatalf("unexpected match failure: %v", failure)
		}
	}()
	checkedMatch(func() (bool, error) { return false, errors.New("match timeout on input private source") })
}

func TestATimeoutCountsOnlyWhenItRepeats(t *testing.T) {
	attempts := 0
	matched := checkedMatch(func() (bool, error) {
		attempts++
		if attempts == 1 {
			return false, errors.New("match timeout")
		}
		return true, nil
	})
	if !matched || attempts != 2 {
		t.Fatalf("got %v after %d attempts", matched, attempts)
	}
}

func TestBooleanMatchFailure(t *testing.T) {
	for _, size := range []int{32, maxPooledTextBytes + 1} {
		pattern, err := Compile("a+", "")
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Repeat("a", size)
		pattern.engineFor(text).MatchTimeout = -time.Second
		func() {
			defer func() {
				if recover() != "JavaScript regular expression match failed or timed out" {
					t.Errorf("expected sanitized match failure for %d bytes", size)
				}
			}()
			pattern.Test(text)
		}()
	}
}

func TestJavaScriptSemantics(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		flags   string
		text    string
		want    bool
	}{
		{"whitespace class covers the no-break space", `^\s$`, "", "\u00a0", true},
		{"whitespace class covers the byte order mark", `^\s$`, "", "\ufeff", true},
		{"dot stops at a carriage return", `^a.b$`, "", "a\rb", false},
		{"dot stops at a line separator", `^a.b$`, "", "a\u2028b", false},
		{"dot matches a line separator with the s flag", `^a.b$`, "s", "a\u2028b", true},
		{"an escaped dot stays literal", `^a\.b$`, "", "axb", false},
		{"a dot in a class stays literal", `^a[.]b$`, "", "a\u2028b", false},
		{"lookahead", `foo(?!bar)`, "", "foobaz", true},
		{"lookbehind", `(?<!\.)\bthen\(`, "", "x.then(", false},
		{"backreference", `(['"])a\1`, "", `"a"`, true},
		{"word class is ASCII", `^\w$`, "", "é", false},
		{"v enables Unicode code point escapes", `^\u{1F600}$`, "v", "😀", true},
		{"v distinguishes Unicode code points", `^\u{1F600}$`, "v", "😁", false},
	}
	for _, testCase := range cases {
		if got := MustCompile(testCase.pattern, testCase.flags).Test(testCase.text); got != testCase.want {
			t.Errorf("%s: /%s/%s on %q = %v, want %v", testCase.name, testCase.pattern, testCase.flags, testCase.text, got, testCase.want)
		}
	}
}

func TestExecReportsByteOffsetsAndUnmatchedGroups(t *testing.T) {
	match := MustCompile(`(é)|(?<letter>b)`, "").ExecFrom("aéb", len("aé"))
	if match == nil || match.Index != len("aé") || match.Groups[0] != "b" {
		t.Fatalf("unexpected match %+v", match)
	}
	if _, matched := match.Group(1); matched {
		t.Errorf("group 1 did not take part in the match")
	}
	if text, matched := match.Named("letter"); !matched || text != "b" {
		t.Errorf("named group = %q, %v", text, matched)
	}
}

func TestAllByteOffsetsAfterMultibyteAndEmptyMatches(t *testing.T) {
	const text = "é😀a中a"
	matches := MustCompile(`(?=😀)|a|$`, "gu").All(text)
	var offsets []int
	for _, match := range matches {
		offsets = append(offsets, match.Index)
	}
	want := []int{len("é"), len("é😀"), len("é😀a中"), len(text)}
	if !reflect.DeepEqual(offsets, want) {
		t.Fatalf("byte offsets = %v, want %v", offsets, want)
	}
}

func BenchmarkSplitSchemaLines(b *testing.B) {
	const schemaLines = 1500
	text := strings.Repeat("  customerId String // café\r\n", schemaLines)
	lineBreak := MustCompile(`\r?\n`, "")
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	for b.Loop() {
		if len(lineBreak.Split(text)) != schemaLines+1 {
			b.Fatal("unexpected line count")
		}
	}
}

func TestReplaceAndSplit(t *testing.T) {
	bracket := func(match *Match) string { return "<" + match.Groups[0] + ">" }
	if got := MustCompile(`a`, "g").Replace("banana", bracket); got != "b<a>n<a>n<a>" {
		t.Errorf("global replace = %q", got)
	}
	if got := MustCompile(`a`, "").Replace("banana", bracket); got != "b<a>nana" {
		t.Errorf("single replace = %q", got)
	}
	if got := MustCompile(`\s*,\s*`, "").Split("a , b,c"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("split = %q", got)
	}
}

func TestSplitEmptyString(t *testing.T) {
	for _, pattern := range []string{"", "^", "$", "a*", "(?=^)", "x?", "(?:)"} {
		if got := MustCompile(pattern, "").Split(""); !reflect.DeepEqual(got, []string{}) {
			t.Errorf("empty input split by /%s/ = %#v, want []", pattern, got)
		}
	}
	for _, pattern := range []string{"x", `\r?\n`, "(?=x)"} {
		if got := MustCompile(pattern, "").Split(""); !reflect.DeepEqual(got, []string{""}) {
			t.Errorf("empty input split by /%s/ = %#v, want one empty string", pattern, got)
		}
	}
}

func TestMissingCaptureNumber(t *testing.T) {
	match := MustCompile("(a)", "").Exec("a")
	for _, number := range []int{-1, 2} {
		if value, matched := match.Group(number); value != "" || matched {
			t.Errorf("capture %d = %q, %v, want no match", number, value, matched)
		}
	}
}

func BenchmarkReplaceAbsentLiteral(benchmark *testing.B) {
	pattern := MustCompile("missing", "g")
	text := strings.Repeat("let item = 1;\r\n", 16384)
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		if pattern.Replace(text, func(*Match) string { return "new" }) != text {
			benchmark.Fatal("changed text with no matches")
		}
	}
}

func TestCompileReportsWhatNewRegExpThrowsOn(t *testing.T) {
	for _, valid := range [][2]string{{`a(b)\1`, "gi"}, {`(?<year>\d{4})`, "u"}, {`.`, ""}} {
		if _, err := Compile(valid[0], valid[1]); err != nil {
			t.Errorf("Compile(%q, %q) failed: %v", valid[0], valid[1], err)
		}
	}
	for _, invalid := range [][2]string{{`(`, ""}, {`[a`, ""}, {`a`, "gg"}, {`a`, "x"}, {`a`, "uv"}} {
		if _, err := Compile(invalid[0], invalid[1]); err == nil {
			t.Errorf("Compile(%q, %q) succeeded", invalid[0], invalid[1])
		}
	}
}

func TestAnchorsFollowJavaScriptLineTerminators(t *testing.T) {
	cases := []struct {
		pattern, flags, text string
		want                 bool
	}{
		{`a$`, "", "a\n", false},
		{`a$`, "", "a", true},
		{`a$`, "m", "a\nb", true},
		{`a$`, "m", "a\r\nb", true},
		{`^b$`, "m", "a\r\nb\r\nc", true},
		{`^b`, "m", "a\rb", true},
		{`^b`, "m", "ab", false},
		{`[^b]$`, "m", "b\nb", false},
		{`^a.c$`, "ms", "a\nc", true},
		{`\^a\$`, "m", "^a$", true},
		{`^a$|b$`, "", "b\n", false},
		{`[$]$`, "", "$\n", false},
		{`[$]$`, "", "$", true},
		{`\$$`, "", "$", true},
		{`\$`, "", "$\n", true},
	}
	for _, test := range cases {
		if got := MustCompile(test.pattern, test.flags).Test(test.text); got != test.want {
			t.Errorf("/%s/%s on %q = %v, want %v", test.pattern, test.flags, test.text, got, test.want)
		}
	}
	if got := MustCompile(`$`, "").Replace("x\n", func(*Match) string { return "!" }); got != "x\n!" {
		t.Errorf("replace at the end of input gave %q", got)
	}
}

func TestWordBoundaryKnowsAsciiOnly(t *testing.T) {
	for _, testCase := range []struct {
		pattern, flags, text string
		want                 []int
	}{
		{`\bhref\b`, "g", "éhref hrefé href", []int{2, 7, 14}},
		{`\bhref\b`, "g", "xhref href_ href", []int{12}},
		{`\bhref\b`, "gi", "ÉHREF", []int{2}},
		{`\Ba`, "g", "éa aa", []int{5}},
		{`[\b]é`, "g", "\bé", []int{0}},
	} {
		got := []int{}
		for _, match := range MustCompile(testCase.pattern, testCase.flags).All(testCase.text) {
			got = append(got, match.Index)
		}
		if !slices.Equal(got, testCase.want) {
			t.Errorf("/%s/%s on %q matches at %v, want %v", testCase.pattern, testCase.flags, testCase.text, got, testCase.want)
		}
	}
	if !MustCompile(`\beval\b`, "").Test("évaluer éeval()") {
		t.Error("Test does not see the word that follows a non-ASCII letter")
	}
}

// An invalid byte is one byte of the text, although the engine reads it as the three-byte U+FFFD.
func TestOffsetsAfterInvalidBytes(t *testing.T) {
	text := "\xff\xffab\xffab\xff"
	pattern := MustCompile(`\W?ab\W?`, "g")
	matches := pattern.All(text)
	if len(matches) != 2 || matches[0].Index != 1 || matches[0].End() != 5 || matches[1].Index != 5 || matches[1].End() != 8 {
		t.Errorf("matches %+v", matches)
	}
	if got := pattern.Replace(text, func(*Match) string { return "-" }); got != "\xff--" {
		t.Errorf("Replace returned %q", got)
	}
	if got := MustCompile(`a`, "g").Split(text); !slices.Equal(got, []string{"\xff\xff", "b\xff", "b\xff"}) {
		t.Errorf("Split returned %q", got)
	}
	if match := MustCompile(`b`, "").ExecFrom(text, 4); match == nil || match.Index != 6 || match.End() != 7 {
		t.Errorf("ExecFrom returned %+v", match)
	}
}

// The line break fast path splits as the engine does.
func TestSplitLinesAgreesWithTheEngine(t *testing.T) {
	fast, engine := MustCompile(lineBreakSource, ""), MustCompile(`(?:\r?\n)`, "")
	for _, text := range []string{"", "\n", "\r", "\r\n", "\r\r\n", "a", "a\r", "a\nb", "a\r\nb\n\n\r\nc\r", "\n\r", "é\r\n\xff\n"} {
		if got, want := fast.Split(text), engine.Split(text); !slices.Equal(got, want) {
			t.Errorf("%q splits into %q, want %q", text, got, want)
		}
	}
}

// The expected matches are Node's.
func TestIgnoreCaseKeepsNonAsciiLettersApart(t *testing.T) {
	for _, testCase := range []struct {
		pattern, flags, text string
		want                 []string
	}{
		{`\bunique\b`, "gi", "UNIQUE\u0130 unique\u212A \u0130unique", []string{"UNIQUE", "unique", "unique"}},
		{`[a-z]+`, "gi", "D\u0130L \u212Ak", []string{"D", "L", "k"}},
		{`key`, "gi", "\u212Aey KEY", []string{"KEY"}},
		{`key`, "giu", "\u212Aey KEY", []string{"\u212Aey", "KEY"}},
		{`key`, "giv", "\u212Aey KEY", []string{"\u212Aey", "KEY"}},
		{`<a[^>]*>`, "gi", "<A \u0130\u212A>", []string{"<A \u0130\u212A>"}},
	} {
		expression := MustCompile(testCase.pattern, testCase.flags)
		got := []string{}
		for _, match := range expression.All(testCase.text) {
			got = append(got, match.Groups[0])
		}
		if !slices.Equal(got, testCase.want) {
			t.Errorf("/%s/%s on %q: want %q, got %q", testCase.pattern, testCase.flags, testCase.text, testCase.want, got)
		}
	}
	if MustCompile(`^[a-z]$`, "i").Test("\u0130") {
		t.Error("/^[a-z]$/i matched the capital dotted i")
	}
}
