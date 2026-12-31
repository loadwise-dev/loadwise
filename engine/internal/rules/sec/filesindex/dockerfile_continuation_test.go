package filesindex

import (
	"strings"
	"testing"
)

func TestDockerfileEscapedContinuation(t *testing.T) {
	// BuildKit checks the byte immediately before the last escape, even in a run of three.
	for _, escape := range []string{"\\", "`"} {
		for count := 1; count <= 4; count++ {
			text := "# escape=" + escape + "\nRUN echo " + strings.Repeat(escape, count) + "\nARG name"
			want := 2
			if count == 1 {
				want = 1
			}
			if got := len(logicalInstructions(text)); got != want {
				t.Errorf("escape %q repeated %d times: got %d instructions, want %d", escape, count, got, want)
			}
		}
	}
}
