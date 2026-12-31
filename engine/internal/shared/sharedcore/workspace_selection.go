// The --workspace selection. Kept in step with lib/shared/workspace-selection.ts, which the Node API uses.
package sharedcore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func workspaceBoundary(fileSystem vfs.FS, root string) func(filename string) bool {
	canonicalRoot := realTarget(fileSystem, root)
	results := map[string]bool{}
	return func(filename string) bool {
		if previous, known := results[filename]; known {
			return previous
		}
		contained := false
		caught(func() {
			// An unresolvable workspace entry cannot be classified as inside the root.
			contained = system.IsPathInsideOrEqual(canonicalRoot, realTarget(fileSystem, filename))
		})
		results[filename] = contained
		return contained
	}
}

// realTarget is realTarget of lib/shared/system/real-target.ts on the scan's file system, so a job records every path
// it resolved as an input of its outcome; the TypeScript throws where this panics. A path that does not exist yet takes
// the real path of its parent and keeps its own name. The virtual file system has no lstat or readlink (decision D12),
// so a dangling symbolic link on the way is kept as named where the TypeScript follows it to its target.
func realTarget(fileSystem vfs.FS, filename string) string {
	if SafeExists(fileSystem, filename) {
		return system.NormalizeSlashes(fileSystem.Realpath(filename))
	}
	// Only a root is its own parent; one that does not exist is where the TypeScript rethrows the realpath error.
	trimmed := withoutTrailingSlashes(slashes(filename))
	if nodeDirname(trimmed) == trimmed {
		throwError("ENOENT: no such file or directory, realpath '" + filename + "'")
	}
	return nodeJoin(realTarget(fileSystem, nodeDirname(trimmed)), nodeBasename(trimmed))
}
