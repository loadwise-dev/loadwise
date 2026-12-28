package jsre_test

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

var tailAtoms = []string{"as", "from", " ", "(", ")", "x", "é", "😀", "\r\n", "\n", ".", "a{", "}", ",", "\xff", "\u0130", "\u212a", "go", "1"}

func TestExecTailIsExecOfTheTail(t *testing.T) {
	patterns := []*jsre.Regexp{
		jsre.MustCompile(`^[\t ]*(?:[1-9]\d*[\t ]*)?(?:--[^\r\n]*)?(?:\r?\n|$)`, ""),
		jsre.MustCompile(`^\s*([\w$]+|"[\w$]+")\s*as\s*\(`, "i"),
		jsre.MustCompile(`\bas(?:\s+(?:not\s+)?materialized)?\s*\(`, "i"),
		jsre.MustCompile(`^\.([a-z_][\w-]*)\s*\{([^{}]*)\}\s*`, ""),
		jsre.MustCompile(`^from\s+(\w+)`, "i"),
		jsre.MustCompile(`k|i\b`, "i"),
	}
	for _, text := range jsretest.Texts(3000, tailAtoms...) {
		input := jsre.NewInput(text)
		for offset := 0; offset <= len(text); offset++ {
			for _, pattern := range patterns {
				want, got := pattern.Exec(text[offset:]), pattern.ExecTail(input, offset)
				if !reflect.DeepEqual(want, got) {
					t.Fatalf("%s on %q from %d: %+v, want %+v", pattern, text, offset, got, want)
				}
			}
		}
	}
}

var quoteAtoms = []string{"'", "\"", "`", "[", "]", "\\", "/*", "*/", "/", "*", "--", "#", "E", "e", " ", "\n", "\r", "\u2028", "é", "x", "1", "?", "$$", "$a$", "OR"}

// The patterns are those of the callers of ReplaceClosable.
func TestReplaceClosableMatchesAsReplace(t *testing.T) {
	cases := []struct {
		pattern *jsre.Regexp
		rules   []jsre.Closable
	}{
		{
			jsre.MustCompile(`'(?:[^']|'')*'|"(?:[^"]|"")*"|\[(?:[^\]]|\]\])*\]`, "g"),
			[]jsre.Closable{jsre.Opener('[', ']', 'x')},
		},
		{
			jsre.MustCompile(`--[^\r\n]*|\/\*[\s\S]*?\*\/`, "g"),
			[]jsre.Closable{jsre.BlockComment('_')},
		},
		{
			jsre.MustCompile(`'(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.)*"|`+"`[^`]*`"+`|--[^\n]*|\/\*[\s\S]*?\*\/`, "g"),
			[]jsre.Closable{jsre.BlockComment('_'), jsre.EscapedQuote('\'', '@', true), jsre.EscapedQuote('"', '@', true)},
		},
		{
			jsre.MustCompile(`--[^\r\n]*|#[^\r\n]*|\/\*[\s\S]*?\*\/|'(?:\\[\s\S]|''|[^'\\])*'|"(?:\\[\s\S]|""|[^"\\])*"|\x60(?:\x60\x60|[^\x60])*\x60|(\$(?:[a-zA-Z_]\w*)?\$)[\s\S]*?\1`, "g"),
			[]jsre.Closable{jsre.BlockComment('&'), jsre.EscapedQuote('\'', '@', false), jsre.EscapedQuote('"', '@', false)},
		},
		{
			jsre.MustCompile(`--[^\r\n]*|#(?:>>?|-)|#(?=(?:\s|\/\*(?:(?!\*\/)[\s\S])*\*\/)*(?:[+~-]\s*)?(?:[0-9]|'[+-]?[0-9]+'|\?|:[a-zA-Z_]\w*\b|\(|[\p{L}_][\p{L}\p{N}_$.]*\s*(?:[<>=+\-*/&|^#(]|\b(?:AND|OR|IS|IN|BETWEEN)\b)))|#[^\r\n]*|\/\*[\s\S]*?\*\/|\b[Ee]'(?:\\[\s\S]|''|[^'\\])*'|'(?:''|[^'])*'|"(?:""|[^"])*"|\x60(?:\x60\x60|[^\x60])*\x60|(\$(?:[a-zA-Z_]\w*)?\$)[\s\S]*?\1`, "gu"),
			[]jsre.Closable{jsre.BlockComment('&'), jsre.EscapedStringPrefix('x')},
		},
		{
			jsre.MustCompile("'(?:\\\\[\\s\\S]|[^'\\\\])*'|\"(?:\\\\[\\s\\S]|[^\"\\\\])*\"|`(?:\\\\[\\s\\S]|[^`\\\\])*`", "g"),
			[]jsre.Closable{jsre.EscapedQuote('\'', '@', false), jsre.EscapedQuote('"', '@', false), jsre.EscapedQuote('`', '@', false)},
		},
		{
			jsre.MustCompile(`'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"`, "g"),
			[]jsre.Closable{jsre.EscapedQuote('\'', '@', true), jsre.EscapedQuote('"', '@', true)},
		},
	}
	replacer := func(match *jsre.Match) string { return "<" + match.Groups[0] + ">" }
	for _, text := range jsretest.Texts(40000, quoteAtoms...) {
		for _, testCase := range cases {
			want, got := testCase.pattern.Replace(text, replacer), testCase.pattern.ReplaceClosable(text, replacer, testCase.rules...)
			if want != got {
				t.Fatalf("%s on %q: %q, want %q", testCase.pattern, text, got, want)
			}
		}
	}
	for _, testCase := range cases {
		for _, unit := range []string{"'\\", "\"\\", "[ ", "/* ", "E'\\'", "#/*\n"} {
			jsretest.FinishesSoon(t, func() { testCase.pattern.ReplaceClosable(jsretest.Hostile(unit), replacer, testCase.rules...) })
		}
	}
}

func TestExecTailInALoopIsLinear(t *testing.T) {
	text := jsretest.Hostile("x ")
	pattern := jsre.MustCompile(`^\s*x`, "")
	input := jsre.NewInput(text)
	jsretest.FinishesSoon(t, func() {
		for offset := 0; offset < len(text); offset += 2 {
			pattern.ExecTail(input, offset)
		}
	})
}
