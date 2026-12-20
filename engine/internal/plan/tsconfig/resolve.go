package tsconfig

import (
	"errors"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// resolveConfigPackage is nodeNextJsonConfigResolver: it finds a config named by package, such as
// `@tsconfig/node20/tsconfig.json`, through node_modules and package.json exports.
func resolveConfigPackage(name, containingFile string, host Host) string {
	resolved := module.ResolveConfig(name, containingFile, resolutionHost{host})
	if !resolved.IsResolved() {
		return ""
	}
	return resolved.ResolvedFileName
}

type resolutionHost struct{ host Host }

func (adapter resolutionHost) FS() vfs.FS { return hostFS(adapter) }
func (adapter resolutionHost) GetCurrentDirectory() string {
	return tspath.NormalizeSlashes(adapter.host.CurrentDirectory())
}

// hostFS exposes the read-only probes of a Host to the module resolver.
type hostFS struct{ host Host }

var errReadOnly = errors.New("tsconfig: read-only file system")

func (fileSystem hostFS) UseCaseSensitiveFileNames() bool {
	return fileSystem.host.UseCaseSensitiveFileNames()
}
func (fileSystem hostFS) FileExists(path string) bool { return fileSystem.host.FileExists(path) }
func (fileSystem hostFS) ReadFile(path string) (string, bool) {
	return fileSystem.host.ReadFile(path)
}
func (fileSystem hostFS) DirectoryExists(path string) bool {
	return fileSystem.host.DirectoryExists(path)
}
func (fileSystem hostFS) Realpath(path string) string {
	return tspath.NormalizeSlashes(fileSystem.host.Realpath(path))
}

func (fileSystem hostFS) GetAccessibleEntries(path string) vfs.Entries {
	entries, err := fileSystem.host.ReadDir(path)
	if err != nil {
		return vfs.Entries{}
	}
	var result vfs.Entries
	for _, entry := range entries {
		switch entry.Kind {
		case EntryFile:
			result.Files = append(result.Files, entry.Name)
		case EntryDirectory:
			result.Directories = append(result.Directories, entry.Name)
		case EntryLink:
			target := tspath.CombinePaths(path, entry.Name)
			if fileSystem.host.FileExists(target) {
				result.Files = append(result.Files, entry.Name)
			} else if fileSystem.host.DirectoryExists(target) {
				result.Directories = append(result.Directories, entry.Name)
			}
		}
	}
	return result
}

func (hostFS) WriteFile(string, string) error             { return errReadOnly }
func (hostFS) AppendFile(string, string) error            { return errReadOnly }
func (hostFS) Remove(string) error                        { return errReadOnly }
func (hostFS) Chtimes(string, time.Time, time.Time) error { return errReadOnly }
func (hostFS) Stat(string) vfs.FileInfo                   { return nil }
func (hostFS) WalkDir(string, vfs.WalkDirFunc) error      { return errReadOnly }
