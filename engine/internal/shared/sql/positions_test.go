package sql

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestByteOffsetsBecomeLinesAndUtf16Columns(t *testing.T) {
	text := "a\nمرحبا x\n😀y"
	index := createPositionIndex(text)
	for offset, want := range map[int]model.SourcePosition{
		0:                        {Line: 1, Column: 1},
		strings.Index(text, "x"): {Line: 2, Column: 7},
		strings.Index(text, "y"): {Line: 3, Column: 3},
	} {
		if got := index.fromByteOffset(offset); got != want {
			t.Errorf("byte %d: %+v, want %+v", offset, got, want)
		}
	}
	// Source read from a file holds U+FFFD where the TypeScript could hold an unpaired surrogate.
	prefix := "x\uFFFD\n"
	index = createPositionIndex(prefix + "SELECT")
	want := model.SourcePosition{Line: 2, Column: 1}
	if got := index.fromByteOffset(len(prefix)); got != want {
		t.Errorf("after a replacement character, by byte: %+v", got)
	}
	if got := index.fromCharOffset(3); got != want {
		t.Errorf("after a replacement character, by character: %+v", got)
	}
}
