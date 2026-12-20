package yamlkit

import (
	"reflect"
	"testing"
)

func lexAll(source string) []string {
	var lexemes []string
	NewLexer().Lex(source, false, func(lexeme string) { lexemes = append(lexemes, lexeme) })
	return lexemes
}

func TestLexerSplitsABlockMap(t *testing.T) {
	got := lexAll("a: 1\nb:\n  - x\n")
	want := []string{DOCUMENT, SCALAR, "a", ":", " ", SCALAR, "1", "\n", SCALAR, "b", ":", "\n", "  ", "-", " ", SCALAR, "x", "\n"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lexemes\n got %q\nwant %q", got, want)
	}
}

func TestLexerDedentLooksAheadOneUTF16Unit(t *testing.T) {
	for _, prefix := range []string{"é", "水", "🌸"} {
		source := "k:\n  - a\n" + prefix + " b\n  - c\n"
		want := []string{DOCUMENT, SCALAR, "k", ":", "\n", "  ", "-", " ", SCALAR, "a", "\n", SCALAR}
		if prefix == "🌸" {
			want = append(want, prefix+" b\n  - c", "\n")
		} else {
			want = append(want, prefix+" b", "\n", "  ", "-", " ", SCALAR, "c", "\n")
		}
		if got := lexAll(source); !reflect.DeepEqual(got, want) {
			t.Errorf("lexemes for %q\n got %q\nwant %q", prefix, got, want)
		}
	}
}

func TestLexerEmitsTheByteOrderMarkAsOneLexeme(t *testing.T) {
	got := lexAll("\uFEFFa\n")
	want := []string{BOM, DOCUMENT, SCALAR, "a", "\n"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lexemes\n got %q\nwant %q", got, want)
	}
}

// The TypeScript calls pushNewline() without yield* after a directive, so the newline comes with the next round.
func TestLexerDirectiveNewlineComesFromTheNextRound(t *testing.T) {
	got := lexAll("%YAML 1.2\n---\na\n")
	want := []string{"%YAML 1.2", "\n", "---", " "}
	if len(got) < 3 || !reflect.DeepEqual(got[:2], want[:2]) {
		t.Fatalf("lexemes %q", got)
	}
}

func TestTokenTypeOf(t *testing.T) {
	cases := map[string]TokenType{
		BOM: TypeByteOrderMark, DOCUMENT: TypeDocMode, FLOWEND: TypeFlowErrorEnd, SCALAR: TypeScalar,
		"---": TypeDocStart, "...": TypeDocEnd, "": TypeNewline, "\r\n": TypeNewline, "-": TypeSeqItemInd,
		"?": TypeExplicitKeyInd, ":": TypeMapValueInd, ",": TypeComma, " x": TypeSpace, "# c": TypeComment,
		"%YAML": TypeDirectiveLine, "*a": TypeAlias, "&a": TypeAnchor, "!t": TypeTag, "'q'": TypeSingleQuoted,
		"\"q\"": TypeDoubleQuoted, "|-": TypeBlockScalarHeader, ">": TypeBlockScalarHeader, "x": "",
	}
	for source, want := range cases {
		if got := TokenTypeOf(source); got != want {
			t.Errorf("TokenTypeOf(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestUTF16Length(t *testing.T) {
	cases := map[string]int{"": 0, "abc": 3, "\u00e9": 1, "\u20ac": 1, "\U0001F600": 2, "a\U0001F600b": 4, "\uFEFF": 1}
	for text, want := range cases {
		if got := UTF16Length(text); got != want {
			t.Errorf("UTF16Length(%q) = %d, want %d", text, got, want)
		}
	}
}
