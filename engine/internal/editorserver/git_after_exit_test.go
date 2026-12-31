package editorserver

import (
	"io"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
)

// A read of the repository that is still running when the editor leaves must not panic.
func TestGitStaysAvailableAfterTheServerStops(t *testing.T) {
	Run(Options{Input: strings.NewReader(""), Output: io.Discard, PackageRoot: t.TempDir()}, "")
	scanservice.RequireGit()
}
