package tsx

import (
	"testing"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

// The reference implementations measure every character, as the shortcuts must agree with them.
func referenceUTF16Len(text string) int {
	length := 0
	for index := 0; index < len(text); {
		character, size := utf8.DecodeRuneInString(text[index:])
		index += size
		if character >= 0x10000 {
			length += 2
		} else {
			length++
		}
	}
	return length
}

func referenceByteOffset(text string, utf16Offset int) int {
	units := 0
	for index := 0; index < len(text); {
		if units >= utf16Offset {
			return index
		}
		character, size := utf8.DecodeRuneInString(text[index:])
		if character >= 0x10000 {
			units += 2
			if units > utf16Offset {
				return index
			}
		} else {
			units++
		}
		index += size
	}
	return len(text)
}

func referenceSlice(text string, start int, end int) string {
	length := referenceUTF16Len(text)
	clamp := func(offset int) int {
		if offset < 0 {
			offset += length
		}
		return min(max(offset, 0), length)
	}
	from, to := clamp(start), clamp(end)
	if from >= to {
		return ""
	}
	return text[referenceByteOffset(text, from):referenceByteOffset(text, to)]
}

// Every string of up to four pieces: ASCII, a line break, 2-, 3- and 4-byte characters, an invalid byte and a
// truncated 4-byte sequence.
func positionTexts() []string {
	pieces := []string{"a", "\n", "é", "€", "😀", "\xff", "\xf0\x9f"}
	texts := []string{""}
	level := []string{""}
	for range 4 {
		var next []string
		for _, prefix := range level {
			for _, piece := range pieces {
				next = append(next, prefix+piece)
			}
		}
		texts = append(texts, next...)
		level = next
	}
	return texts
}

func TestTextOffsetShortcutsMatchMeasuringEveryCharacter(t *testing.T) {
	for _, text := range positionTexts() {
		length := referenceUTF16Len(text)
		if got := UTF16Len(text); got != length {
			t.Fatalf("UTF16Len(%q) = %d, want %d", text, got, length)
		}
		for offset := -1; offset <= length+2; offset++ {
			if got, want := ByteOffset(text, offset), referenceByteOffset(text, offset); got != want {
				t.Fatalf("ByteOffset(%q, %d) = %d, want %d", text, offset, got, want)
			}
		}
		for start := -length - 2; start <= length+2; start++ {
			if got, want := SliceFrom(text, start), referenceSlice(text, start, length); got != want {
				t.Fatalf("SliceFrom(%q, %d) = %q, want %q", text, start, got, want)
			}
			for end := -length - 2; end <= length+2; end++ {
				if got, want := Slice(text, start, end), referenceSlice(text, start, end); got != want {
					t.Fatalf("Slice(%q, %d, %d) = %q, want %q", text, start, end, got, want)
				}
			}
		}
	}
	if got := Slice("😀", 1, 2); got != "😀" {
		t.Fatalf(`Slice("😀", 1, 2) = %q, want the whole pair as JavaScript's lone surrogate has no UTF-8 form`, got)
	}
}

func TestECMALineMatchesTheLineAndCharacterLookup(t *testing.T) {
	sources := []string{
		"",
		"const a = '😀😀';\r\nconst b = 2;\r\n\r\n// done\r\n",
		"const a = 1;\u2028const b = 2;\u2029\u2029const c = 3;\rconst d = 4;\n",
		"const text = `😀\n\n😀`;\nfunction f(x: number) {\n  return x;\n}",
	}
	for _, source := range sources {
		file := parseForTest("/project/lines.ts", source)
		for position := 0; position <= len(source); position++ {
			want, _ := scanner.GetECMALineAndUTF16CharacterOfPosition(file, position)
			if got := ECMALine(file, position); got != want {
				t.Fatalf("ECMALine(%q, %d) = %d, want %d", source, position, got, want)
			}
		}
		for _, position := range []int{-1, len(source) + 1} {
			func() {
				defer func() {
					if recover() == nil {
						t.Fatalf("ECMALine(%q, %d) did not panic like the line-and-character lookup", source, position)
					}
				}()
				ECMALine(file, position)
			}()
		}
	}
}
