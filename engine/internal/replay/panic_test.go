package replay

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func init() {
	observed.RegisterRunner("replay-panics", func(string, []string, string) observed.Answer { panic("broken runner") })
}

// The check runs when its stored result cannot be compared with the disk.
func TestAPanicWhileComparingAStoredResultMeansItIsNotUsed(t *testing.T) {
	entry := manifest{queries: []observed.Query{{Runner: "replay-panics", Args: []string{"config"}}}}
	if what := entry.changed(); !strings.Contains(what, "broken runner") {
		t.Errorf("changed() = %q", what)
	}
}

// Storing runs after the report is printed, so its failure may not end the process.
func TestAPanicWhileStoringIsOnlyNoted(t *testing.T) {
	observed.Start()
	attempt := &Attempt{started: time.Now(), check: Check{Argv: []string{"check"}, Directory: t.TempDir(), Trusted: func() bool { panic("broken store") }}}
	attempt.Store(Outcome{})
	if attempt.note != "the result was not stored: broken store" {
		t.Errorf("note = %q", attempt.note)
	}
}
