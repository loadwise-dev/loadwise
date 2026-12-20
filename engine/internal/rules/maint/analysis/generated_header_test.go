package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestHeaderPrefixIsTheJavaScriptSlice(t *testing.T) {
	texts := []string{
		"",
		"short",
		strings.Repeat("a", generatedHeaderLength-1) + "😀tail",
		strings.Repeat("a", generatedHeaderLength-2) + "😀tail",
		strings.Repeat("é", generatedHeaderLength+3),
		strings.Repeat("a", generatedHeaderLength-1) + "\xff\xfe",
	}
	for _, text := range texts {
		for _, units := range []int{0, 1, generatedHeaderLength} {
			if got, want := text[:tsx.ByteOffset(text, units)], tsx.Slice(text, 0, units); got != want {
				t.Errorf("prefix of %d units of a %d-byte text = %q, want %q", units, len(text), got, want)
			}
		}
	}
}
