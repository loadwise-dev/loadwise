// Port of lib/shared/system/project-directory.ts.
package system

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// IsProjectDirectory is isProjectDirectory: whether the path is a folder. A missing path or a file below a file
// reads as not a directory; the file system interface reports no other failure.
func IsProjectDirectory(fileSystem vfs.FS, filename string) bool {
	return fileSystem.DirectoryExists(filename)
}
