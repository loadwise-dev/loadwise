// Port of lib/performance/workspace-sources.ts.
package perfcore

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// WorkspaceEntryFinder returns `ok` false for the TypeScript `undefined`.
type WorkspaceEntryFinder func(directory string, subpath string) (string, bool)

// workspaceEntry is one cached lookup; ok is false for a cached `undefined`.
type workspaceEntry struct {
	entry string
	ok    bool
}

// CacheWorkspaceEntries: a workspace entry is looked up for every unresolved import of the package, and each lookup
// probes many candidate files.
func CacheWorkspaceEntries(fileSystem vfs.FS) WorkspaceEntryFinder {
	var mutex sync.Mutex
	entries := map[string]workspaceEntry{}
	return func(directory string, subpath string) (string, bool) {
		key := directory + "\x00" + subpath
		mutex.Lock()
		defer mutex.Unlock()
		if _, known := entries[key]; !known {
			entry, ok := sharedcore.WorkspaceSourceEntry(fileSystem, directory, subpath)
			entries[key] = workspaceEntry{entry: entry, ok: ok}
		}
		cached := entries[key]
		return cached.entry, cached.ok
	}
}

// isRelativeOrAbsoluteSpecifier is `/^[./]/.test(text) || path.isAbsolute(text)`.
func isRelativeOrAbsoluteSpecifier(specifier string) bool {
	return len(specifier) > 0 && (specifier[0] == '.' || specifier[0] == '/') || isAbsolutePath(specifier)
}

// isAbsolutePath is path.isAbsolute: a leading separator counts on Windows too, where filepath wants a drive.
func isAbsolutePath(file string) bool {
	return filepath.IsAbs(file) || strings.HasPrefix(file, "/") || runtime.GOOS == "windows" && strings.HasPrefix(file, "\\")
}

// resolveWorkspaceSources: imports of a sibling workspace package whose built entry is missing (or that is not linked
// into node_modules) fall back to its source, so rules still see the types it exports. Packages outside the
// repository are never guessed. typescript-go asks `ResolveUnresolvedModule` only after standard resolution failed,
// which is the TypeScript's `resolution.resolvedModule` check; the file name it returns stands for the resolved module.
// It returns "" where the TypeScript returns the failed resolution.
func resolveWorkspaceSources(workspacePackages map[string]string, findWorkspaceEntry WorkspaceEntryFinder, moduleName string) string {
	if isRelativeOrAbsoluteSpecifier(moduleName) {
		return ""
	}
	name := system.PackageNameOf(moduleName)
	directory, known := workspacePackages[name]
	if !known || directory == "" {
		return ""
	}
	subpath := jskit.SliceFrom(moduleName, jskit.Length(name)+1)
	resolvedFileName, found := findWorkspaceEntry(directory, subpath)
	if !found || resolvedFileName == "" {
		return ""
	}
	return resolvedFileName
}
