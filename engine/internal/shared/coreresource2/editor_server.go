package coreresource2

// What the language server checks of a fix's source snapshot with its own reads (internal/editorserver).

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"

// SourceHash is sourceHash of fix-source-snapshot.ts.
func SourceHash(texts []string) string { return sourceHash(texts) }

// ProjectMembershipHash is projectMembership of fix-project-membership.ts, false when it cannot be listed.
func ProjectMembershipHash(fileSystem vfs.FS, root string) (string, bool) {
	inventory, ok := projectInventory(fileSystem, root, false)
	if !ok {
		return "", false
	}
	return inventory.hash, true
}
