// Port of lib/shared/project-root.ts.
package sharedcore

import (
	"os"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// RealDirectory is realDirectory. The file system's Realpath returns a path it cannot resolve unchanged, where
// fs.realpathSync.native throws and the TypeScript falls back to path.resolve.
func RealDirectory(fileSystem vfs.FS, directory string) string {
	if !SafeExists(fileSystem, directory) {
		return nodeResolve(directory)
	}
	return system.NormalizeSlashes(fileSystem.Realpath(directory))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// operatingSystemTemporaryDirectory is os.tmpdir() of Node, with forward slashes.
func operatingSystemTemporaryDirectory() string {
	var directory string
	if runtime.GOOS == "windows" {
		directory = firstNonEmpty(os.Getenv("TEMP"), os.Getenv("TMP"))
		if directory == "" {
			directory = firstNonEmpty(os.Getenv("SystemRoot"), os.Getenv("windir")) + "\\temp"
		}
	} else {
		directory = firstNonEmpty(os.Getenv("TMPDIR"), os.Getenv("TMP"), os.Getenv("TEMP"), "/tmp")
	}
	directory = slashes(directory)
	if len(directory) > 1 && strings.HasSuffix(directory, "/") && !strings.HasSuffix(directory, ":/") {
		directory = directory[:len(directory)-1]
	}
	return directory
}

var realTempDirKey = rule.NewKey[string]("sharedcore.realTempDir")

// realTemporaryDirectory is realTemporaryDirectory. TypeScript caches the answer in a module variable; here it is
// cached per scan so repeated IsTempRoot checks avoid redundant Realpath calls.
func realTemporaryDirectory(fileSystem vfs.FS) string {
	if provider, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan }); ok {
		if scan := provider.LoadwiseScan(); scan != nil {
			return realTempDirKey.InScan(scan, func() string {
				return RealDirectory(fileSystem, operatingSystemTemporaryDirectory())
			})
		}
	}
	return RealDirectory(fileSystem, operatingSystemTemporaryDirectory())
}

// SafeExists checks whether `target` exists without throwing on sandboxed or restricted parent directories.
func SafeExists(fileSystem vfs.FS, target string) bool {
	return fileSystem.FileExists(target) || fileSystem.DirectoryExists(target)
}

// safeExists is SafeExists for the callers inside this package.
func safeExists(fileSystem vfs.FS, target string) bool {
	return SafeExists(fileSystem, target)
}

// IsTempRoot returns true when `directory` resolves to the OS temporary root, stopping upward project walks
// so a manifest above `os.tmpdir()` never claims throwaway temp projects.
func IsTempRoot(fileSystem vfs.FS, directory string) bool {
	return RealDirectory(fileSystem, directory) == realTemporaryDirectory(fileSystem)
}

// A path that does not exist yet, such as a file an ignore rule is asked about, keeps the real
// spelling of its nearest existing ancestor so it compares with a resolved base.
func realExistingPrefix(fileSystem vfs.FS, target string) string {
	missing := []string{}
	for current := nodeResolve(target); ; current = nodeDirname(current) {
		if SafeExists(fileSystem, current) {
			parts := []string{system.NormalizeSlashes(fileSystem.Realpath(current))}
			for index := len(missing) - 1; index >= 0; index-- {
				parts = append(parts, missing[index])
			}
			return nodeJoin(parts...)
		}
		if current == nodeDirname(current) {
			return nodeResolve(target)
		}
		missing = append(missing, nodeBasename(current))
	}
}

// RelativeToBase keeps a named symlink under the base. Compare real parent directories only when the
// base and file use different spellings, such as a symlinked macOS temporary root.
func RelativeToBase(fileSystem vfs.FS, base string, file string) string {
	relativeFile := nodeRelative(base, file)
	if strings.HasPrefix(relativeFile, "..") || nodeIsAbsolute(relativeFile) {
		realFileParent := realExistingPrefix(fileSystem, nodeDirname(file))
		relativeFile = nodeRelative(RealDirectory(fileSystem, base), nodeJoin(realFileParent, nodeBasename(file)))
	}
	return system.ToPosixPath(relativeFile)
}
