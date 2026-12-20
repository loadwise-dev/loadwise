package swallowed

import (
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// TODO(shared): mirrors lib/shared/project-root.ts (isTempRoot, safeExists) and the path helpers of Node's `path`
// module the project walks use; move to its helper unit.

// projectPaths answers the questions about the project layout that execution-context.ts keeps module-level caches
// for. The disk is read through the file system of the program (or of the scan, for a file no program holds), so the
// job that asked depends on what it looked at.
type projectPaths struct {
	fileSystem        vfs.FS
	packageRoots      rule.Memo[string, string]
	workspaceRoots    rule.Memo[string, string]
	workspacePrefixes rule.Memo[string, string]

	temporaryDirectoryOnce sync.Once
	temporaryDirectory     string
}

var (
	programProjectPaths = rule.NewKey[*projectPaths]("swallowed-project-paths")
	scanProjectPaths    = rule.NewKey[*projectPaths]("swallowed-project-paths-of-scan")
)

// projectPathsOf is the project layout cache of the file's program, or of the scan for a standalone file.
func projectPathsOf(context *rule.Context) *projectPaths {
	create := func() *projectPaths { return &projectPaths{fileSystem: context.FS()} }
	if context.Program != nil {
		return programProjectPaths.InProgram(context.Program, create)
	}
	return scanProjectPaths.InScan(context.Scan, create)
}

// parentDirectory is path.dirname on an absolute path with forward slashes; a root is its own parent.
func parentDirectory(directory string) string {
	index := strings.LastIndexByte(directory, '/')
	switch {
	case index < 0:
		return directory
	case index == 0:
		return "/"
	case strings.HasSuffix(directory[:index], ":"):
		return directory[:index+1]
	}
	return directory[:index]
}

// baseName is path.basename.
func baseName(file string) string {
	return file[strings.LastIndexByte(file, '/')+1:]
}

// joinPath is path.join(directory, name) for a plain entry name.
func joinPath(directory string, name string) string {
	if strings.HasSuffix(directory, "/") {
		return directory + name
	}
	return directory + "/" + name
}

// isAbsolutePath is path.isAbsolute for a path with forward slashes.
func isAbsolutePath(file string) bool {
	return strings.HasPrefix(file, "/") || (len(file) > 2 && file[1] == ':' && file[2] == '/')
}

// safeExists mirrors safeExists: whether the path exists as a file or a directory.
func (paths *projectPaths) safeExists(path string) bool {
	return paths.fileSystem.FileExists(path) || paths.fileSystem.DirectoryExists(path)
}

// hasAnyMarker is `markers.some((marker) => safeExists(path.join(directory, marker)))`.
func (paths *projectPaths) hasAnyMarker(directory string, markers []string) bool {
	for _, marker := range markers {
		if paths.safeExists(joinPath(directory, marker)) {
			return true
		}
	}
	return false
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
	directory = strings.ReplaceAll(directory, "\\", "/")
	if len(directory) > 1 && strings.HasSuffix(directory, "/") && !strings.HasSuffix(directory, ":/") {
		directory = directory[:len(directory)-1]
	}
	return directory
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// isTempRoot mirrors isTempRoot: the directory resolves to the OS temporary root, which stops upward project walks so a
// manifest above it never claims throwaway temp projects. realDirectory falls back to the path itself, which is what
// the file system's Realpath returns for a path it cannot resolve.
func (paths *projectPaths) isTempRoot(directory string) bool {
	paths.temporaryDirectoryOnce.Do(func() {
		paths.temporaryDirectory = paths.fileSystem.Realpath(operatingSystemTemporaryDirectory())
	})
	return paths.fileSystem.Realpath(directory) == paths.temporaryDirectory
}
