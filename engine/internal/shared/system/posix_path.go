// Forward-slash path spelling.
package system

import (
	"cmp"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Two ways to get forward slashes, kept apart on purpose. An OS path such as `path.relative` output only
// uses the platform separator, and on POSIX a backslash is a legal filename character, so `toPosixPath`
// splits on `path.sep` and leaves POSIX paths untouched. Compiler file names, globs and user input may mix
// both separators on any platform, so `normalizeSlashes` converts every backslash.

// PathFlavor is the part of Node's `path` module (`path.posix` or `path.win32`) that the path helpers read. The
// TypeScript declares one `PathFlavor` in posix-path.ts and another in path-inside.ts (`Pick<..., 'relative' |
// 'isAbsolute' | 'sep'>`); both are this one type here, so a field a caller does not read stays nil.
type PathFlavor struct {
	Sep        string
	Relative   func(from string, to string) string
	IsAbsolute func(file string) bool
}

// nativePathFlavor is Node's `path` for the running platform.
func nativePathFlavor() PathFlavor {
	return PathFlavor{Sep: string(os.PathSeparator), Relative: nativeRelative, IsAbsolute: nativeIsAbsolute}
}

// flavorOf is the `pathFlavor: PathFlavor = path` default parameter.
func flavorOf(pathFlavor []PathFlavor) PathFlavor {
	if len(pathFlavor) > 0 {
		return pathFlavor[0]
	}
	return nativePathFlavor()
}

// nativeResolve is path.resolve(file) on the platform's own separators, without the process's working directory: the
// engine's files are absolute, and a relative path stays relative (only cleaned), so two relative paths still compare
// as they would after resolving both against the same directory.
func nativeResolve(file string) string {
	return filepath.Clean(file)
}

// nativeIsAbsolute is path.isAbsolute: on Windows a leading separator or a drive letter followed by one.
func nativeIsAbsolute(file string) bool {
	if runtime.GOOS != "windows" {
		return strings.HasPrefix(file, "/")
	}
	if strings.HasPrefix(file, "/") || strings.HasPrefix(file, "\\") {
		return true
	}
	if len(file) < 3 || file[1] != ':' || (file[2] != '/' && file[2] != '\\') {
		return false
	}
	letter := file[0]
	return letter >= 'a' && letter <= 'z' || letter >= 'A' && letter <= 'Z'
}

// nativeRelative is path.relative(from, to): both are resolved first, the same path gives ”, and a path on another
// Windows drive comes out as the resolved `to`.
func nativeRelative(from string, to string) string {
	resolvedFrom, resolvedTo := nativeResolve(from), nativeResolve(to)
	if resolvedFrom == resolvedTo || runtime.GOOS == "windows" && strings.EqualFold(resolvedFrom, resolvedTo) {
		return ""
	}
	relative, err := filepath.Rel(resolvedFrom, resolvedTo)
	if err != nil {
		return resolvedTo
	}
	return relative
}

// ToPosixPath is an OS path with the platform separator replaced by `/`; a no-op on POSIX.
func ToPosixPath(filePath string, pathFlavor ...PathFlavor) string {
	return strings.Join(strings.Split(filePath, flavorOf(pathFlavor).Sep), "/")
}

// RelativePosix is `path.relative(from, to)` with `/` separators.
func RelativePosix(from string, to string, pathFlavor ...PathFlavor) string {
	flavor := flavorOf(pathFlavor)
	return ToPosixPath(flavor.Relative(from, to), flavor)
}

// RelativeToCurrentDirectory is relativeToWorkingDirectory with the scan's working directory passed in
// (rule.Scan.CurrentDirectory, or CurrentDirectory(fileSystem)): a path relative to it with `/` separators, as findings
// report files; `”` for the directory itself.
func RelativeToCurrentDirectory(currentDirectory string, filename string) string {
	if !nativeIsAbsolute(filename) {
		// path.relative resolves `to` against the working directory first, so "" is the directory itself.
		filename = filepath.Join(currentDirectory, filename)
	}
	return RelativePosix(currentDirectory, filename)
}

// CurrentDirectory is process.cwd() of the scan a file system of the engine belongs to; "" for any other file system,
// such as the in-memory ones of a test, where paths are absolute already.
func CurrentDirectory(fileSystem vfs.FS) (directory string) {
	defer func() {
		if recover() != nil {
			directory = ""
		}
	}()
	return rule.ScanOf(fileSystem).CurrentDirectory
}

// CheckedDirectory is the folder the run checks, or the current directory of a scan that does not say; "" for a file
// system that belongs to no scan.
func CheckedDirectory(fileSystem vfs.FS) string {
	current := CurrentDirectory(fileSystem)
	if current == "" {
		return ""
	}
	return cmp.Or(rule.ScanOf(fileSystem).CheckedDirectory, current)
}

// AbsolutePath is the forward-slash absolute path that typescript-go path helpers expect; a relative file name is
// read from the scan's working directory.
func AbsolutePath(fileSystem vfs.FS, file string) string {
	if !tspath.IsRootedDiskPath(file) {
		file = tspath.CombinePaths(CurrentDirectory(fileSystem), file)
	}
	return tspath.NormalizePath(file)
}

// NormalizeSlashes is the text with every backslash replaced by `/`, whatever the platform.
func NormalizeSlashes(text string) string {
	return strings.ReplaceAll(text, "\\", "/")
}

// nativeDirname is path.dirname on the platform's own separators.
func nativeDirname(file string) string {
	return filepath.Dir(file)
}

// nativeNormalize is path.normalize on the platform's own separators.
func nativeNormalize(file string) string {
	return filepath.Clean(file)
}

// virtualPath is an OS path as the virtual file system takes it: forward slashes.
func virtualPath(file string) string {
	return filepath.ToSlash(file)
}
