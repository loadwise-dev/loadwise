package editorserver

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestLongSourceRangesMatchShortLines(t *testing.T) {
	const sample = "😀😀 ; -12.34f + .5 + foo_bar(1.2.3) /*😀*/ 名"
	prefix := strings.Repeat("😀 ", shortLineBytes)
	prefixUnits := jskit.Length(prefix)
	for _, language := range []string{"typescript", "python"} {
		prefixColumns, columns := prefixUnits, jskit.Length(sample)
		if language == "python" {
			prefixColumns, columns = utf8.RuneCountInString(prefix), utf8.RuneCountInString(sample)
		}
		short := newDocument("sample", sample, language, nil, false)
		long := newDocument("sample", prefix+sample+"\r\n"+sample, language, nil, false)
		for column := 1; column <= columns+2; column++ {
			want := sourceRange(1, column, short)
			want.Start.Character += prefixUnits
			want.End.Character += prefixUnits
			if got := sourceRange(1, prefixColumns+column, long); got != want {
				t.Fatalf("%s column %d: got %v, want %v", language, column, got, want)
			}
		}
		if got := sourceRange(2, 1, long); got != (textRange{position{1, 0}, position{1, 4}}) {
			t.Fatalf("%s second line: %v", language, got)
		}
		if got := sourceRange(3, 1, long); got.Start != got.End || got.End != (position{1, jskit.Length(sample)}) {
			t.Fatalf("%s past end: %v", language, got)
		}
	}
}

func TestSourceRangesBelongToOneSnapshot(t *testing.T) {
	const prefix = shortLineBytes + 1
	saved := newDocument("sample.ts", strings.Repeat(" ", prefix)+"old", "", nil, false)
	live := newDocument("sample.ts", strings.Repeat(" ", prefix)+"newName", "", nil, true)
	for _, document := range []*editorDocument{saved, live, saved} {
		want := textRange{position{0, prefix}, position{0, len(document.text)}}
		if got := sourceRange(1, prefix+1, document); got != want {
			t.Fatalf("range %v, want %v", got, want)
		}
	}
}
