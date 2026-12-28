package testprogram

import (
	"io/fs"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// UnreadableFS is a file system on which the named files and folders exist and reading them is refused, which a test
// cannot set up with real permissions on every host. Notes made through it go to Program.
type UnreadableFS struct {
	vfs.FS
	Paths   []string
	Program *rule.Program
}

// LoadwiseProgram is what rule.ProgramOfFS looks for.
func (refused UnreadableFS) LoadwiseProgram() *rule.Program { return refused.Program }

func (refused UnreadableFS) ReadFileOrFailure(path string) (string, string) {
	if slices.Contains(refused.Paths, path) {
		return "", rule.FailureNotPermitted
	}
	return rule.ReadFileOrFailure(refused.FS, path)
}

func (refused UnreadableFS) ReadFile(path string) (string, bool) {
	text, code := refused.ReadFileOrFailure(path)
	return text, code == ""
}

func (refused UnreadableFS) GetAccessibleEntries(path string) vfs.Entries {
	if slices.Contains(refused.Paths, path) {
		return vfs.Entries{}
	}
	return refused.FS.GetAccessibleEntries(path)
}

func (refused UnreadableFS) WalkDir(root string, visit vfs.WalkDirFunc) error {
	if slices.Contains(refused.Paths, root) {
		return visit(root, nil, fs.ErrPermission)
	}
	return refused.FS.WalkDir(root, visit)
}
