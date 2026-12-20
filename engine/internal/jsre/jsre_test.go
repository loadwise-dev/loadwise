package jsre

import (
	"reflect"
	"strings"
	"testing"
)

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
