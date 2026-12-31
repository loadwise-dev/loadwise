package jsre

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestNonASCIIFolds(t *testing.T) {
	for character := rune(utf8.RuneSelf); character <= unicode.MaxRune; character++ {
		if unicode.ToLower(character) < utf8.RuneSelf || unicode.ToUpper(character) < utf8.RuneSelf || unicode.SimpleFold(character) < utf8.RuneSelf {
			if !mayFoldToASCII(string(character)) {
				t.Errorf("missing ASCII fold for %U", character)
			}
		}
	}
	for _, flags := range []string{"i", "iu"} {
		pattern := MustCompile("kiosk", flags)
		for _, text := range []string{"café", "東京 KIOSK", "Kiosk", "kİosk", "kıosk", "kioſk", "\xffkiosk"} {
			if pattern.Test(text) != pattern.testWithoutFilter(text) {
				t.Errorf("prefilter changed match for %q with flags %s", text, flags)
			}
		}
		if possible, decided := pattern.literals().filter.verdict("café"); possible || !decided {
			t.Error("expected to rule out unrelated accented text")
		}
	}
}

func TestPrefilterLiterals(t *testing.T) {
	cases := []struct {
		pattern, flags string
		literals       []string
		exact          bool
	}{
		{`PRIVATE KEY`, "", []string{"PRIVATE KEY"}, true},
		{`(?:open|go[ \t]+-x)`, "", []string{"open", "go ", "go\t"}, false},
		{`go[ \t]*-x`, "", []string{"go"}, false},
		{`md5|sha-?1`, "i", []string{"md5", "sha"}, false},
		{`before|\.pre\b`, "i", []string{"before", ".pre"}, false},
		{`\baction|\bexport\s*\*`, "", []string{"action", "export"}, false},
		{`(?<![A-Za-z0-9_-])phx_[2-9A-HJ-NP-Za-km-z]{48,49}(?![A-Za-z0-9_-])`, "g", []string{"phx_"}, false},
		{`^[a-z][a-z0-9+.-]*:\/\/[^\s:/?#@]*:([^\s/?#@]+)@[^\s/?#@]`, "i", []string{"://"}, false},
		{`(?:abc|de)fgh`, "", []string{"fgh"}, false},
		{`(?:abcd|efgh)x`, "", []string{"abcd", "efgh"}, false},
		{`(?:abcd)+x`, "", []string{"abcd"}, false},
		{`ab{2}c`, "", nil, false},
		{`abc{2}de`, "", []string{"ab"}, false},
		{`x{,2}yz`, "", []string{",2"}, false},
		{`\x41BC`, "", []string{"BC"}, false},
		{`\u0041BCD`, "", []string{"BCD"}, false},
		{`\k<name>abc`, "", []string{"abc"}, false},
		{`(?<name>abc)\k<name>`, "", []string{"abc"}, false},
		{`[]abc]`, "", []string{"abc"}, false},
		{`[\]]abc`, "", []string{"abc"}, false},
		{`(?=abc)de`, "", []string{"de"}, false},
		{`a|bc`, "", nil, false},
		{`abc|.`, "", nil, false},
		{`(?i:abc)`, "", nil, false},
		{`abc`, "v", nil, false},
		{`(?:😀|α|�)x`, "", nil, false},
		{`café`, "i", nil, false},
		{`café`, "", []string{"café"}, false},
		{`a\.b`, "", []string{"a.b"}, true},
		{`ab(`, "", nil, false},
		{`ab)`, "", nil, false},
	}
	for _, c := range cases {
		filter := newPrefilter(c.pattern, c.flags)
		var literals []string
		exact := false
		if filter != nil {
			literals, exact = filter.literals, filter.exact
		}
		if !reflect.DeepEqual(literals, c.literals) || exact != c.exact {
			t.Errorf("/%s/%s: literals %q exact %v, want %q exact %v", c.pattern, c.flags, literals, exact, c.literals, c.exact)
		}
	}
}

func TestPrefilterAgreesWithRegexp2(t *testing.T) {
	patterns := [][2]string{
		{`PRIVATE KEY`, ""}, {`private key`, "i"}, {`md5|sha-?1`, "i"}, {`before|\.pre\b`, "i"},
		{`\baction|\bexport\s*\*`, ""}, {`(?:ab|cd)+ef`, "g"}, {`k\.s`, "i"}, {`ks`, "i"}, {`is`, "i"},
		{`a.b`, ""}, {`(?<!x)ab`, "g"}, {`(ab)\1`, ""}, {`ab$`, "m"}, {`^ab`, "m"}, {`::`, "i"},
	}
	alphabet := []string{"a", "b", "A", "B", "k", "K", "s", "S", "i", "I", ".", "-", ":", "e", "f", "c", "d", "x",
		"\n", "\r", " ", "\u212a", "\u017f", "\u0130", "\u0131", "é", "\xff", "PRIVATE KEY", "private key", "md5",
		"SHA1", "sha-1", "before", ".pre", "action", "export *"}
	random := rand.New(rand.NewPCG(1, 2))
	for _, p := range patterns {
		compiled := MustCompile(p[0], p[1])
		for range 4000 {
			var text strings.Builder
			for range random.IntN(12) {
				text.WriteString(alphabet[random.IntN(len(alphabet))])
			}
			input := text.String()
			if got, want := compiled.Test(input), compiled.testWithoutFilter(input); got != want {
				t.Fatalf("/%s/%s on %q: Test %v, regexp2 %v", p[0], p[1], input, got, want)
			}
			if got, want := len(compiled.All(input)), len(compiled.allWithoutFilter(input)); got != want {
				t.Fatalf("/%s/%s on %q: All found %d, regexp2 %d", p[0], p[1], input, got, want)
			}
		}
	}
}

func TestContainsFoldASCIIAgreesWithLowering(t *testing.T) {
	alphabet := []string{"a", "A", "e", "E", "t", "q", "Q", "_", ".", " ", "(", "1", "é", "\u212a", "\xff"}
	random := rand.New(rand.NewPCG(3, 4))
	pick := func(length int) string {
		var text strings.Builder
		for range length {
			text.WriteString(alphabet[random.IntN(len(alphabet))])
		}
		return text.String()
	}
	for range 200000 {
		text := pick(random.IntN(24))
		literal := strings.Map(func(character rune) rune {
			if character < utf8.RuneSelf {
				return rune(lowerASCII(byte(character)))
			}
			return character
		}, pick(1+random.IntN(4)))
		lowered := []byte(text)
		for index, character := range lowered {
			lowered[index] = lowerASCII(character)
		}
		if got, want := containsFoldASCII(text, literal, anchorOffset(literal)), strings.Contains(string(lowered), literal); got != want {
			t.Fatalf("containsFoldASCII(%q, %q) = %v, want %v", text, literal, got, want)
		}
		wantASCII := strings.IndexFunc(text, func(character rune) bool { return character >= utf8.RuneSelf }) < 0
		if isASCII(text) != wantASCII {
			t.Fatalf("isASCII(%q) = %v", text, !wantASCII)
		}
	}
}

func BenchmarkContainsFoldASCII(b *testing.B) {
	text := strings.Repeat("export function handleRequest(request, response) { return response.json(request.body) }\n", 200)
	for _, literal := range []string{"private key", "static", "password", "eslint-"} {
		b.Run(literal, func(b *testing.B) {
			anchor := anchorOffset(literal)
			for b.Loop() {
				containsFoldASCII(text, literal, anchor)
			}
		})
	}
}
