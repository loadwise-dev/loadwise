package secfiles

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// OfflineNote is offlineNote of lib/security/deps/cli.ts.
const OfflineNote = "Note: dependency vulnerability checks need --online; skipped them."

var (
	legacyLockfiles = []string{"npm-shrinkwrap.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock"}
	newerLockfiles  = []string{"Cargo.lock", "deno.lock", "bun.lock", "bun.lockb"}
)

// HasLockfile is hasLockfile of lib/security/deps/scan.ts: whether findLockfile of lockfiles.ts finds one from the
// directory (absolute, `/` separators) up to the home folder or the temporary root.
func HasLockfile(fileSystem vfs.FS, directory string) bool {
	home, err := os.UserHomeDir()
	realHome := ""
	if err == nil {
		realHome = sharedcore.RealDirectory(fileSystem, system.NormalizeSlashes(home))
	}
	lockfileAt := func(root string, names []string) bool {
		for _, name := range names {
			if sharedcore.SafeExists(fileSystem, tspath.CombinePaths(root, name)) {
				return true
			}
		}
		return false
	}
	newer := false
	for current := tspath.GetNormalizedAbsolutePath(directory, ""); ; current = tspath.GetDirectoryPath(current) {
		if sharedcore.IsTempRoot(fileSystem, current) {
			return newer
		}
		if lockfileAt(current, legacyLockfiles) {
			return true
		}
		newer = newer || lockfileAt(current, newerLockfiles)
		parent := tspath.GetDirectoryPath(current)
		realParent := ""
		if sharedcore.SafeExists(fileSystem, parent) {
			realParent = sharedcore.RealDirectory(fileSystem, parent)
		}
		if parent == current || (realParent != "" && realParent == realHome) || sharedcore.IsTempRoot(fileSystem, parent) {
			return newer
		}
	}
}
