package checkrun

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// What Node prints when neither the review inbox nor a folder of its own takes the report.
func TestReviewHandoffOverTheSizeLimit(t *testing.T) {
	context := &Context{check: &lwconfig.CheckOptions{Directory: t.TempDir()}}
	got := context.deliverReview(strings.Repeat("x", maxReviewReportBytes+1))
	want := "Could not save the report in the project review inbox: Loadwise review event exceeds the size limit.\n" +
		"Loadwise could not save a private handoff: Loadwise review event exceeds the size limit.\n" +
		"Give your agent this terminal output. For a fresh scan, run a read-only check with the same scope and capture its --json output.\n"
	if got != want {
		t.Errorf("got %q", got)
	}
}
