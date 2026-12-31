// The real file a write would reach through links.
package fixwrite

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/nativepath"
)

const maxSymbolicLinkDepth = 40

// realpath is fs.realpathSync.native: unlike filepath.EvalSymlinks it follows Windows junctions. Tests stand in for
// links they cannot create.
var realpath = nativepath.Realpath

// nativeResolve is path.resolve(file) on the platform's own separators. The write side runs for the CLI, whose working
// directory is the process's, so a relative path resolves against it as in Node.
func nativeResolve(file string) string {
	resolved, err := filepath.Abs(file)
	if err != nil {
		return filepath.Clean(file)
	}
	return resolved
}

// pathRoot is path.parse(filename).root.
func pathRoot(filename string) string {
	if runtime.GOOS != "windows" {
		if strings.HasPrefix(filename, "/") {
			return "/"
		}
		return ""
	}
	volume := filepath.VolumeName(filename)
	rest := filename[len(volume):]
	if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "\\") {
		return volume + rest[:1]
	}
	return volume
}

// resolveFrom is `path.resolve(base, target)`: a target with a root but no drive, such as `\\x` on Windows, takes the
// drive of `base`.
func resolveFrom(base string, target string) string {
	if filepath.IsAbs(target) {
		return nativeResolve(target)
	}
	if runtime.GOOS == "windows" && filepath.VolumeName(target) == "" && len(target) > 0 && (target[0] == '\\' || target[0] == '/') {
		return nativeResolve(filepath.VolumeName(base) + target)
	}
	return nativeResolve(filepath.Join(base, target))
}

// isLink is lstat(path).isSymbolicLink() of Node, which is also true for a Windows junction; Go's Lstat calls one an
// irregular file. Windows marks more than links that way, such as a file kept in the cloud, and only a link says where
// it leads. A link that cannot be read stays one, so doubt refuses.
func isLink(path string) bool {
	if !observed.IsSymlinkOrReparsePoint(path) {
		return false
	}
	_, err := os.Readlink(path)
	return !errors.Is(err, os.ErrNotExist)
}

// RealTarget resolves links even when a proposed destination's parent directory does not exist yet (including
// dangling symlinks). It is on the write side of a fix and goes to the operating system directly: the virtual file
// system has no `lstat` or `readlink`, and no program job writes.
func RealTarget(filename string, depth ...int) (string, error) {
	currentDepth := 0
	if len(depth) > 0 {
		currentDepth = depth[0]
	}
	if currentDepth > maxSymbolicLinkDepth {
		return "", errors.New("Too many levels of symbolic links")
	}
	resolved, err := realpath(filename)
	if err == nil {
		return nativeResolve(resolved), nil
	}
	if system.ErrorCode(err) != "ENOENT" {
		// Node names the call it made, not the ones the resolution made on the way. macOS gives the bare error code.
		var pathError *os.PathError
		if errors.As(err, &pathError) {
			err = pathError.Err
		}
		return "", &os.PathError{Op: "realpath", Path: filename, Err: err}
	}
	// A trailing separator forces lstat to follow the final link instead of inspecting it.
	root := pathRoot(filename)
	for len(filename) > len(root) && (strings.HasSuffix(filename, string(os.PathSeparator)) || strings.HasSuffix(filename, "/")) {
		filename = filename[:len(filename)-1]
	}
	if filepath.Dir(filename) == filename {
		return "", err
	}
	parent, parentErr := RealTarget(filepath.Dir(filename), currentDepth)
	if parentErr != nil {
		return "", parentErr
	}
	if isLink(filename) {
		destination, readErr := os.Readlink(filename)
		if readErr != nil {
			return "", readErr
		}
		return RealTarget(resolveFrom(parent, destination), currentDepth+1)
	}
	return filepath.Join(parent, filepath.Base(filename)), nil
}
