package observed

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/nativepath"
)

func init() {
	RegisterRunner(MissingGitRunner, func(_ string, candidates []string, _ string) Answer {
		for _, candidate := range candidates {
			if !filepath.IsAbs(candidate) || filepath.Base(candidate) != "git.exe" {
				return Answer{Failure: "invalid Git executable probe"}
			}
			// Follow junctions as the original lookup did. A different error
			// cannot prove that the executable is still missing.
			if _, err := nativepath.Realpath(candidate); !errors.Is(err, os.ErrNotExist) {
				return Answer{Failure: "Git executable no longer known to be absent"}
			}
		}
		return Answer{}
	})
}
