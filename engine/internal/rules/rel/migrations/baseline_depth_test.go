package migrations

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestABaselineNestedPastTheLimitIsNotCalledInvalidJSON(t *testing.T) {
	const depth = 20_000
	for contents, want := range map[string]string{
		strings.Repeat("[", depth) + strings.Repeat("]", depth): "Migration baseline file is nested too deeply to read: ",
		"{": "Migration baseline file contains invalid JSON: ",
	} {
		_, err := readBaseline(vfstest.FromMap(map[string]string{"/p/baseline.json": contents}, false), "/p/baseline.json")
		if _, mistake := err.(*CLIError); !mistake || err.Error() != want+filepath.FromSlash("/p/baseline.json") {
			t.Errorf("error %v, want %s", err, want)
		}
	}
}
