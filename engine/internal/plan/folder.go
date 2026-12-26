package plan

import (
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
)

// CheckFolder is what Plan.CheckFolder answers, for a caller that has no finished plan.
func CheckFolder(cwd, directory string) (workspace.CheckFolder, error) {
	tree := files.NewWorkingTree()
	return workspace.CheckFolderFacts(cwd, directory, &lister{cwd: cwd, tree: tree, source: files.WorkspaceSource(directory, tree)})
}
