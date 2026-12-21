package template

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestLineAndColumnMatchesItsDefinition(t *testing.T) {
	// Whole characters of every width, a line break, and stray bytes that are not valid UTF-8 on their own.
	pieces := []string{"a", " ", "\n", "é", "€", "😀", "\xc3", "\xa9", "\xf0\x9f"}
	random := rand.New(rand.NewPCG(1, 2))
	for range 500 {
		var builder strings.Builder
		for range random.IntN(400) {
			builder.WriteString(pieces[random.IntN(len(pieces))])
		}
		text := builder.String()
		source := newTemplateSource(text, len(text), nil)
		for range 200 {
			offset := random.IntN(len(text) + 1)
			lineStart := strings.LastIndexByte(text[:offset], '\n') + 1
			want := LineColumn{Line: strings.Count(text[:offset], "\n") + 1, Column: tsx.UTF16Len(text[lineStart:offset]) + 1}
			if got := source.lineAndColumn(offset); got != want {
				t.Fatalf("lineAndColumn(%d) of %q = %+v, want %+v", offset, text, got, want)
			}
		}
	}
}

func TestLineAndColumnOfALongNonASCIILineStaysFast(t *testing.T) {
	element := "<p class={a}>é</p>"
	text := strings.Repeat(element, 20_000)
	source := newTemplateSource(text, len(text), nil)
	started := time.Now()
	for offset := 0; offset < len(text); offset += len(element) {
		source.lineAndColumn(offset)
		source.lineAndColumn(offset + len("<p "))
	}
	// Counting from the start of the line each time takes seconds; the marks take milliseconds.
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("40000 positions on one line took %v", elapsed)
	}
}
