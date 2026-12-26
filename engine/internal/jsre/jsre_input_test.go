package jsre

import (
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestOutOfRangeOffsets(t *testing.T) {
	for _, text := range []string{"", "x", "éx"} {
		input := NewInput(text)
		for _, source := range []string{"^", "x?"} {
			pattern := MustCompile(source, "")
			for _, offset := range []int{-1, len(text) + 1} {
				if pattern.ExecInput(input, offset) != nil || pattern.ExecFrom(text, offset) != nil || pattern.ExecTail(input, offset) != nil {
					t.Errorf("%q matched %q at invalid offset %d", source, text, offset)
				}
			}
		}
		if match := MustCompile("^", "").ExecTail(input, len(text)); match == nil || match.Index != 0 {
			t.Errorf("missing match at the start of the empty tail of %q", text)
		}
	}
}

func TestPreparedInputAcrossFlags(t *testing.T) {
	for _, text := range []string{"aK k", "aİ i", "İé kK İ\xff i", "漢x i", "x k"} {
		input := NewInput(text)
		var workers sync.WaitGroup
		for _, flags := range []string{"i", "iu", "", "i", "iu"} {
			pattern := MustCompile(`(?<word>\b[ikx]\b)|([İK])`, flags)
			workers.Go(func() {
				for offset := 0; offset <= len(text); offset++ {
					if got, want := pattern.ExecInput(input, offset), pattern.ExecFrom(text, offset); !reflect.DeepEqual(got, want) {
						t.Errorf("ExecInput %q /%s at %d: %+v, want %+v", text, flags, offset, got, want)
					}
					if got, want := pattern.ExecTail(input, offset), pattern.Exec(text[offset:]); !reflect.DeepEqual(got, want) {
						t.Errorf("ExecTail %q /%s at %d: %+v, want %+v", text, flags, offset, got, want)
					}
				}
			})
		}
		workers.Wait()
	}
}

func BenchmarkPreparedUnicodeOffsets(benchmark *testing.B) {
	pattern := MustCompile(`\b(?<word>x)\b`, "i")
	input := NewInput(strings.Repeat("x ", 32768) + "İK")
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		pattern.ExecInput(input, 2)
		pattern.ExecTail(input, 2)
	}
}

func TestNamedCaptureMetadata(t *testing.T) {
	for _, source := range []string{`(a)(?<word>b)?`, `(a)(?'word'b)?`} {
		matches := MustCompile(source, "g").All("a ab")
		if len(matches) != 2 {
			t.Fatalf("%s: got %d matches", source, len(matches))
		}
		if _, matched := matches[0].Named("word"); matched {
			t.Error("optional capture should be absent")
		}
		if value, matched := matches[1].Named("word"); !matched || value != "b" {
			t.Errorf("%s: missing named capture", source)
		}
		if _, matched := matches[1].Named("1"); matched {
			t.Error("a numbered capture must not appear in named groups")
		}
	}
}

func TestExecInputAgreesWithExecFrom(t *testing.T) {
	pattern := MustCompile(`(é|a)(b+)`, "")
	for _, text := range []string{"", "xxabbxxab", "é😀ébb ab", "😀😀abéb"} {
		input := NewInput(text)
		for offset := range text {
			if got, want := pattern.ExecInput(input, offset), pattern.ExecFrom(text, offset); !reflect.DeepEqual(got, want) {
				t.Errorf("ExecInput(%q, %d) = %+v, want %+v", text, offset, got, want)
			}
		}
	}
}
