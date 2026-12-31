package fixwrite

// File access for a project's fixes. Every path must stay inside a project root, also after resolving links, and a byte
// order mark is kept out of the matched text and written back.

import (
	"errors"
	iofs "io/fs"
	"os"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// ByteOrderMark starts a file some Windows editors write.
const ByteOrderMark = "\uFEFF"

type projectRoot struct{ named, real string }

// ProjectAccess is the file access of a fix.
type ProjectAccess struct {
	base  string
	roots []projectRoot
	// marked holds the files read with a byte order mark, by file key.
	marked map[string]bool
}

// NewProjectAccess limits access to roots. base is the folder fix paths are relative to: the project root for
// maintainability, the working directory for the checkers whose finding paths are relative to it. A run that names
// files in several projects has a root for each.
func NewProjectAccess(roots []string, base string) (*ProjectAccess, error) {
	access := &ProjectAccess{base: base, marked: map[string]bool{}}
	for _, root := range roots {
		named := nativeResolve(root)
		real, err := RealTarget(named)
		if err != nil {
			return nil, err
		}
		access.roots = append(access.roots, projectRoot{named, real})
	}
	return access, nil
}

func (access *ProjectAccess) contains(absolute, real string, inside func(root, candidate string) bool) bool {
	for _, root := range access.roots {
		// The working directory can use the canonical spelling of a root supplied through an alias.
		if (inside(root.named, absolute) || inside(root.real, absolute)) && inside(root.real, real) {
			return true
		}
	}
	return false
}

func isInside(root, candidate string) bool { return system.IsPathInside(root, candidate) }

func isInsideOrEqual(root, candidate string) bool { return system.IsPathInsideOrEqual(root, candidate) }

// resolve is the real path of a file a fix may touch, or why it may not.
func (access *ProjectAccess) resolve(file string, inside func(root, candidate string) bool) (string, error) {
	if strings.Contains(file, "\x00") {
		return "", errors.New("Invalid file path outside project root: " + file)
	}
	absolute := resolveFrom(access.base, file)
	// A file that does not exist yet resolves through its nearest existing folder.
	real, err := RealTarget(absolute)
	if err != nil {
		return "", err
	}
	if !access.contains(absolute, real, inside) {
		return "", errors.New("Refusing to access file outside project root: " + file)
	}
	// Fixes read their files before writing. Check the entire fix before any writes begin.
	target, err := identityOfPath(real)
	switch {
	case err == nil && target.regular && target.links > 1:
		return "", UsageError("Refusing to fix a hard-linked file: " + file)
	case err == nil:
		return real, nil
	case !errors.Is(err, iofs.ErrNotExist):
		return "", err
	}
	if isLink(absolute) {
		return "", errors.New("Refusing to fix a dangling symbolic link: " + file)
	}
	return real, nil
}

// RequireFixable fails when a fix may not touch the file.
func (access *ProjectAccess) RequireFixable(file string) error {
	_, err := access.resolve(file, isInside)
	return err
}

// ResolveDirectory is the real path of a folder in the project, or of the project itself.
func (access *ProjectAccess) ResolveDirectory(directory string) (string, error) {
	real, err := access.resolve(directory, isInsideOrEqual)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("Expected project directory: " + directory)
	}
	return real, nil
}

// ReadSnapshotText reads a source of a snapshot without its byte order mark; false when it exceeds maximumBytes or is
// not UTF-8.
func (access *ProjectAccess) ReadSnapshotText(file string, maximumBytes int64) (string, bool, error) {
	real, err := access.resolve(file, isInside)
	if err != nil {
		return "", false, err
	}
	text, ok, err := ReadBoundedText(real, maximumBytes)
	return strings.TrimPrefix(text, ByteOrderMark), ok, err
}

// ReadFile reads a file to fix without its byte order mark, which WriteFiles puts back.
func (access *ProjectAccess) ReadFile(file string) (string, error) {
	real, err := access.resolve(file, isInside)
	if err != nil {
		return "", err
	}
	text, err := ReadText(real)
	if err != nil {
		return "", err
	}
	unmarked, marked := strings.CutPrefix(text, ByteOrderMark)
	if marked {
		access.marked[system.FileKey(real)] = true
	}
	return unmarked, nil
}

// WriteFiles writes the edits of one finding as a unit, which leaves findings accepted before it as they are. File
// names are those of the fix, and Before and After are without a byte order mark.
func (access *ProjectAccess) WriteFiles(edits []Edit, beforeWrite func() error) error {
	resolved := make([]Edit, len(edits))
	for index, edit := range edits {
		real, err := access.resolve(edit.File, isInside)
		if err != nil {
			return err
		}
		resolved[index] = Edit{File: real, Before: edit.Before, After: edit.After}
		if !access.marked[system.FileKey(real)] {
			continue
		}
		for _, text := range []**string{&resolved[index].Before, &resolved[index].After} {
			if *text != nil {
				marked := ByteOrderMark + **text
				*text = &marked
			}
		}
	}
	return WriteBatch(resolved, BatchHooks{BeforeWrite: func() error {
		for index, edit := range edits {
			real, err := access.resolve(edit.File, isInside)
			if err != nil {
				return err
			}
			if real != resolved[index].File {
				return changedWhileApplying(edit.File)
			}
		}
		if beforeWrite != nil {
			return beforeWrite()
		}
		return nil
	}})
}

// Resolve is path.resolve(base, file).
func Resolve(base, file string) string { return resolveFrom(base, file) }
