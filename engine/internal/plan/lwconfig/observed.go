package lwconfig

import (
	"os/exec"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Scope checks run before the scan. RunGit applies repository settings and
// records the query once for replay, including lookups that resolve HEAD.
func runGit(directory string, args ...string) (system.GitResult, error) {
	defer scanservice.EnableGit()()
	result := system.RunGit(directory, args, system.GitRunOptions{UseCwd: true})
	if result.NotFound {
		return result, newError(missingGit)
	}
	if result.Error != nil {
		return result, newError(result.Error.Error())
	}
	return result, nil
}

// missingGit is how os/exec reports a git that is not on PATH.
var missingGit = (&exec.Error{Name: "git", Err: exec.ErrNotFound}).Error()
