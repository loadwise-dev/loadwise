package template

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestTextFromLongLines(t *testing.T) {
	prefix := strings.Repeat("x", 127)
	document := &MarkupDocument{Text: prefix + "😀tail\n" + prefix + "ab\nend"}
	for _, test := range []struct {
		line, column int
		want         string
	}{
		{2, 129, "b\nend"},
		{1, 130, "tail\n" + prefix + "ab\nend"},
		{1, 129, "tail\n" + prefix + "ab\nend"}, // Inside a surrogate pair rounds forward.
		{1, 128, "😀tail\n" + prefix + "ab\nend"},
		{1, 135, "\n" + prefix + "ab\nend"},
		{2, 200, "\nend"},
		{3, 0, "end"},
		{4, 1, ""},
	} {
		if got := TextFrom(document, test.line, test.column); got != test.want {
			t.Errorf("at %d:%d got %q, want %q", test.line, test.column, got, test.want)
		}
	}
}

func TestWrittenValueLongLines(t *testing.T) {
	for _, prefix := range []string{strings.Repeat("a", 160), strings.Repeat("é😀", 53) + "x"} {
		attribute := &MarkupAttribute{Line: 2, Column: 161}
		for text, want := range map[string]string{
			"title='first\nsecond'": "first\nsecond",
			"title={value}":         "value",
			"title=\n'not inline'":  "",
		} {
			document := &MarkupDocument{Text: "start\n" + prefix + text}
			if got := WrittenValue(document, attribute); got != want {
				t.Errorf("attribute %q: got %q, want %q", text, got, want)
			}
		}
	}
}

func TestTextFromConcurrentColumns(t *testing.T) {
	text := strings.Repeat("a", 2*unitMarkStride-1) + strings.Repeat("😀ébc", 100)
	document := &MarkupDocument{Text: text}
	var readers sync.WaitGroup
	for _, start := range []int{0, 127, 512, 64} {
		readers.Go(func() {
			for step := range len(text) {
				column := 1 + (start+step)%len(text)
				want := text[byteOffsetOfColumn(text, column):]
				if got := TextFrom(document, 1, column); got != want {
					t.Errorf("column %d returned %d bytes, want %d", column, len(got), len(want))
					return
				}
			}
		})
	}
	readers.Wait()
}

func BenchmarkWrittenValueSingleRead(b *testing.B) {
	const mebibyte = 1 << 20
	const title = `title="value"`
	for _, sample := range []struct {
		name, prefix string
		size         int
	}{
		{"Short", "<button ", 80},
		{"ShortColumn65", strings.Repeat(" ", 64), 96},
		{"ASCII1MiB", strings.Repeat(" ", 64), mebibyte},
		{"Unicode1MiB", strings.Repeat("é", 64), mebibyte},
	} {
		b.Run(sample.name, func(b *testing.B) {
			text := sample.prefix + title + strings.Repeat(" ", sample.size-len(sample.prefix)-len(title))
			attribute := &MarkupAttribute{Line: 1, Column: 1 + tsx.UTF16Len(sample.prefix)}
			b.ReportAllocs()
			for b.Loop() {
				if WrittenValue(&MarkupDocument{Text: text}, attribute) != "value" {
					b.Fatal("wrong title")
				}
			}
		})
	}
}

func BenchmarkWrittenValueLongLine(b *testing.B) {
	for _, sample := range []struct{ name, value string }{{"ASCII", "text"}, {"Emoji", "😀"}} {
		for _, count := range []int{1024, 4096} {
			text := strings.Repeat(`<button title="`+sample.value+`"></button>`, count)
			parsed := TemplateDocument("buttons.html", text, DialectHTML, nil)
			if len(parsed.Roots) != count {
				b.Fatalf("parsed %d buttons, want %d", len(parsed.Roots), count)
			}
			for _, mode := range []string{"Cold", "Warm"} {
				b.Run(fmt.Sprintf("%s/%d/%s", sample.name, count, mode), func(b *testing.B) {
					document := &MarkupDocument{Text: text}
					if mode == "Warm" {
						WrittenValue(document, parsed.Roots[count-1].Attributes[0])
					}
					b.ReportAllocs()
					for b.Loop() {
						if mode == "Cold" {
							document = &MarkupDocument{Text: text}
						}
						for _, button := range parsed.Roots {
							if WrittenValue(document, button.Attributes[0]) != sample.value {
								b.Fatal("wrong title")
							}
						}
					}
				})
			}
		}
	}
}
