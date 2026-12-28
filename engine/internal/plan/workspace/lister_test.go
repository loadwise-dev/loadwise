package workspace

import (
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/cachedvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// systemLister lists files with the engine's port of project-files.ts, sharing one Git listing per repository.
type systemLister struct {
	fileSystem vfs.FS
	gitEntries model.GitEntrySource
}

func newSystemLister(root string) *systemLister {
	fileSystem := cachedvfs.From(osvfs.FS())
	return &systemLister{fileSystem: fileSystem, gitEntries: system.WorkspaceGitEntries(fileSystem, filepath.ToSlash(root), nil)}
}

func (lister *systemLister) List(request ListRequest) (Listing, error) {
	defer scanservice.EnableGit()()
	var coverage *system.InventoryCoverage
	skipped := []model.SkippedFile{}
	if request.CollectSkipped {
		coverage = &system.InventoryCoverage{SkippedFiles: &skipped}
	}
	files, err := system.ListFiles(lister.fileSystem, filepath.ToSlash(request.Dir), system.InventoryOptions{
		Exclude: request.Exclude, IsIgnored: request.IsIgnored, GitEntries: lister.gitEntries, Coverage: coverage})
	if err != nil {
		return Listing{}, err
	}
	listing := Listing{Files: files}
	for _, file := range skipped {
		listing.SkippedFiles = append(listing.SkippedFiles, SkippedFile{File: file.File, Reason: file.Reason})
	}
	return listing, nil
}
