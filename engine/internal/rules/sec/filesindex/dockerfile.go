// Port of lib/security/files/dockerfile.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// IsDockerfile is isDockerfile of dockerfile.ts.
func IsDockerfile(file string) bool {
	panic(rule.NotPorted("R-sec-files-index", "IsDockerfile"))
}

// HasLockfileBeside is hasLockfileBeside of dockerfile.ts (reads the file system).
func HasLockfileBeside(fileSystem vfs.FS, file string) bool {
	panic(rule.NotPorted("R-sec-files-index", "HasLockfileBeside"))
}

// CheckDockerfile is checkDockerfile of dockerfile.ts. lockfileBeside is nil when undefined, which defaults to
// HasLockfileBeside(fileSystem, file) (hence the file system parameter).
func CheckDockerfile(fileSystem vfs.FS, file string, text string, lockfileBeside *bool) []model.FileFinding {
	panic(rule.NotPorted("R-sec-files-index", "CheckDockerfile"))
}
