package secfiles

import (
	"os"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// OfflineNote is the note a dependency scan prints when it runs offline.
const OfflineNote = "Note: dependency vulnerability checks need --online; skipped them."

// LockfileKind is one lockfile name: the package manager that owns it and the format that reads it.
type LockfileKind struct{ File, Manager, Format string }

var (
	legacyLockfiles = []LockfileKind{
		{"npm-shrinkwrap.json", "npm", "npm"}, {"package-lock.json", "npm", "npm"},
		{"pnpm-lock.yaml", "pnpm", "pnpm"}, {"yarn.lock", "yarn", "yarn"},
	}
	// NewerLockfiles are read only where no legacy lockfile is found.
	NewerLockfiles = []LockfileKind{
		{"Cargo.lock", "cargo", "cargo"}, {"deno.lock", "deno", "deno"},
		{"bun.lock", "bun", "bun"}, {"bun.lockb", "bun", "bun-binary"},
	}
)

// Lockfile is a lockfile findLockfile of lockfiles.ts chose: Root (`/` separators) holds it.
type Lockfile struct {
	LockfileKind
	Root string
	// SkippedNested is the path of a nearer newer lockfile the workspace one was preferred to, else "".
	SkippedNested string
}

// HasLockfile reports whether the folder has a lockfile the dependency scan can read.
func HasLockfile(fileSystem vfs.FS, directory string) bool {
	_, found := FindLockfile(fileSystem, directory)
	return found
}

// FindLockfile searches from the directory (absolute, `/` separators) up to the home folder or the temporary root:
// the first npm, pnpm or Yarn lockfile, else the nearest newer one.
func FindLockfile(fileSystem vfs.FS, directory string) (Lockfile, bool) {
	home, err := os.UserHomeDir()
	realHome := ""
	if err == nil {
		realHome = sharedcore.RealDirectory(fileSystem, system.NormalizeSlashes(home))
	}
	lockfileAt := func(root string, kinds []LockfileKind) (Lockfile, bool) {
		index := slices.IndexFunc(kinds, func(kind LockfileKind) bool {
			return sharedcore.SafeExists(fileSystem, tspath.CombinePaths(root, kind.File))
		})
		if index < 0 {
			return Lockfile{}, false
		}
		return Lockfile{LockfileKind: kinds[index], Root: root}, true
	}
	var newer Lockfile
	hasNewer := false
	for current := tspath.GetNormalizedAbsolutePath(directory, ""); ; current = tspath.GetDirectoryPath(current) {
		if sharedcore.IsTempRoot(fileSystem, current) {
			return newer, hasNewer
		}
		if legacy, found := lockfileAt(current, legacyLockfiles); found {
			if hasNewer {
				legacy.SkippedNested = tspath.CombinePaths(newer.Root, newer.File)
			}
			return legacy, true
		}
		if !hasNewer {
			newer, hasNewer = lockfileAt(current, NewerLockfiles)
		}
		parent := tspath.GetDirectoryPath(current)
		realParent := ""
		if sharedcore.SafeExists(fileSystem, parent) {
			realParent = sharedcore.RealDirectory(fileSystem, parent)
		}
		if parent == current || (realParent != "" && realParent == realHome) || sharedcore.IsTempRoot(fileSystem, parent) {
			return newer, hasNewer
		}
	}
}
