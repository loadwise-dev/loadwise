package syntaxops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/wrapvfs"
)

// ReadTsconfig keeps project references separate from bases because references are not inherited via extends.
func ReadTsconfig(config string) (files, bases, references []string) {
	// A relative base is tried verbatim before TypeScript falls back to adding
	// .json. Its return takes precedence even while the fallback still exists.
	disk := newDiskFS()
	exists := disk.FS.FileExists
	var missing collections.SyncSet[string]
	disk.FS = wrapvfs.Wrap(disk.FS, wrapvfs.Replacements{FileExists: func(path string) bool {
		found := exists(path)
		if !found && !strings.HasSuffix(path, tspath.ExtensionJson) {
			missing.Add(path)
		}
		return found
	}})
	result, parsed := readTsconfig(config, disk)
	if parsed == nil {
		return result.Files, result.ExtendedFiles, nil
	}
	bases = result.ExtendedFiles
	for _, file := range result.ExtendedFiles {
		if exact, ok := strings.CutSuffix(file, tspath.ExtensionJson); ok && missing.Has(exact) {
			bases = append(bases, exact)
		}
	}
	for _, reference := range parsed.ProjectReferences() {
		references = append(references, core.ResolveProjectReferencePath(reference))
	}
	for _, problem := range parsed.Errors {
		if problem.Code() != diagnostics.File_0_not_found.Code() || problem.File() == nil {
			continue
		}
		// For a missing relative or absolute base, TypeScript tried both paths but retained neither.
		// Package names use module resolution and do not identify a file beside the config.
		base := problem.MessageArgs()[0]
		if !tspath.IsRootedDiskPath(base) && !strings.HasPrefix(base, "./") && !strings.HasPrefix(base, "../") {
			continue
		}
		path := tspath.GetNormalizedAbsolutePath(base, tspath.GetDirectoryPath(problem.File().FileName()))
		bases = append(bases, path, path+tspath.ExtensionJson)
	}
	return result.Files, bases, references
}
