package syntaxops

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestUTF16OffsetsFollowCharacterStarts(t *testing.T) {
	for _, text := range []string{
		"", "ascii\r\n", "🍎", "abc🍎def", "é\r\nend", "start\t界",
		"a\u2028中\u2029🍎\r\n", "A\xff\x80z", "\xe2\x82", "a\xf0\x9f\x98z",
	} {
		offsets := utf16OffsetsOf(text)
		for index := -1; index <= len(text)+1; index++ {
			// The compiler may ask for a byte inside a rune. Report the rune's starting position.
			start := 0
			for boundary := range text {
				if boundary > index {
					break
				}
				start = boundary
			}
			if index >= len(text) {
				start = len(text)
			}
			want := len(utf16.Encode([]rune(text[:start])))
			if got := offsets.at(index); got != want {
				t.Fatalf("%q at byte %d: got %d, want %d", text, index, got, want)
			}
		}
	}
}

func BenchmarkUTF16Offsets(benchmark *testing.B) {
	const rows = 8192
	half := strings.Repeat("const item = 1;\r\n", rows)
	for _, sample := range []struct{ name, text string }{
		{"ASCII", half + half},
		{"OneComment", half + "// 中文 🍎\r\n" + half},
		{"Unicode", strings.Repeat("const item = '🍎';\r\n", rows*2)},
	} {
		benchmark.Run(sample.name, func(benchmark *testing.B) {
			benchmark.ReportAllocs()
			benchmark.SetBytes(int64(len(sample.text)))
			for benchmark.Loop() {
				offsets := utf16OffsetsOf(sample.text)
				if offsets.at(len(sample.text)) < rows {
					benchmark.Fatal("truncated offset")
				}
			}
		})
	}
}
