package jsre

import (
	"reflect"
	"testing"
)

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
