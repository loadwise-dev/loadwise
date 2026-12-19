// Port of lib/shared/system/file-key.ts.
package system

import (
	"runtime"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

// FileKey: files are compared by resolved path. Windows paths compare case-insensitively, and git, the compiler and
// editors can spell the same path with different case, such as the drive letter.
func FileKey(filename string) string {
	resolved := nativeResolve(filename)
	if runtime.GOOS == "windows" {
		return jskit.ToLowerCase(resolved)
	}
	return resolved
}
