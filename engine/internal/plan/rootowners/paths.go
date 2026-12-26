package rootowners

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// caseSensitive is ts.sys.useCaseSensitiveFileNames.
var caseSensitive = runtime.GOOS != "windows" && runtime.GOOS != "darwin"

// resolvePath is path.resolve of node:path for one path.
func resolvePath(file string) string {
	if filepath.IsAbs(file) {
		return filepath.Clean(file)
	}
	if absolute, err := filepath.Abs(file); err == nil {
		return absolute
	}
	return filepath.Clean(file)
}

// nativeDirname is path.dirname of node:path.
func nativeDirname(file string) string { return filepath.Dir(file) }

// canonical is canonicalFileName(path.resolve(file)) of lib/performance/probe-caches.ts.
func canonical(file string) string { return canonicalResolved(resolvePath(file)) }

func canonicalResolved(resolved string) string {
	if caseSensitive {
		return resolved
	}
	return tspath.ToFileNameLowerCase(resolved)
}

// keyInsideOrEqual is isPathInsideOrEqual(folder, file) over the file keys of two resolved paths. path.relative
// lower-cases both sides on Windows as FileKey does, so the file lies inside when its key extends the folder's at a
// separator; a root folder such as `C:\` ends with one already.
func keyInsideOrEqual(folderKey, fileKey string) bool {
	if !strings.HasPrefix(fileKey, folderKey) {
		return false
	}
	if len(fileKey) == len(folderKey) || strings.HasSuffix(folderKey, string(filepath.Separator)) {
		return true
	}
	return fileKey[len(folderKey)] == filepath.Separator
}

// workingDirectory is process.cwd() in TypeScript's normalized spelling.
func workingDirectory() string {
	directory, err := os.Getwd()
	if err != nil {
		return "/"
	}
	return tspath.NormalizePath(directory)
}
