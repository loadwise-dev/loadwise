package checkrun

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

func TestEveryCheckersIgnoredOptionNoteIsKeptOnce(t *testing.T) {
	const note = "Note: tsconfig.json(1,21) Unknown compiler option 'newerOption'. Ignored.\n"
	first := &text.ChildRun{Stderr: note}
	second := &text.ChildRun{Stderr: note + "Note: another.\n"}
	runs := dedupeIgnoredOptionNotes([]*text.ChildRun{first, nil, second})
	if runs[0].Stderr != note || runs[2].Stderr != "Note: another.\n" {
		t.Fatalf("stderr = %q and %q", runs[0].Stderr, runs[2].Stderr)
	}
}
