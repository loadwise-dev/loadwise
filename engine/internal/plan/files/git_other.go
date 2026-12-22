//go:build !windows

package files

import (
	"os/exec"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func hideWindow(*exec.Cmd) {}

// executableFile is fs.accessSync(path, fs.constants.X_OK).
func executableFile(path string) bool {
	err := syscall.Access(path, 1)
	observed.Looked(path, err)
	return err == nil
}
