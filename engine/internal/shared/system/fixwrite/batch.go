package fixwrite

// Batch writing of fix updates: a batch of edits is staged beside its files, checked again and put in place, and a
// failure puts every file back.

import (
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Edit is one file of a batch: Before is nil for a file to create, After is nil for a file to remove.
type Edit struct {
	File          string
	Before, After *string
}

// BatchHooks are called while a batch is written; each may be nil.
type BatchHooks struct {
	// BeforeWrite runs once everything is staged; an error keeps every file as it is.
	BeforeWrite func() error
	// OnCommit runs after the last write; an error rolls the batch back.
	OnCommit func() error
	// OnRestored runs after a failed batch was put back completely.
	OnRestored func() error
}

// UnrestoredError says which files a failed batch could not put back.
type UnrestoredError struct {
	Cause error
	Files []string
}

func (failure *UnrestoredError) Error() string {
	return failure.Cause.Error() + failure.Suffix()
}

// Suffix follows the text of the cause.
func (failure *UnrestoredError) Suffix() string {
	return " Review files that could not be restored: " + strings.Join(failure.Files, ", ")
}

func (failure *UnrestoredError) Unwrap() error { return failure.Cause }

type stagedEdit struct {
	Edit
	temporary, backup string
	ownership         *fileOwnership
	keepBackup        bool
}

// folder modes and the mode of a created file, both narrowed by the umask.
const (
	newFolderMode = 0o777
	newFileMode   = 0o644
)

// WriteBatch stages all writes before replacing any file, so a later failure can put back the earlier ones.
func WriteBatch(edits []Edit, hooks BatchHooks) error {
	release := HoldInterrupts()
	defer release()
	batch := &batch{createdFolders: map[string]os.FileInfo{}}
	defer batch.cleanUp()
	err := batch.write(edits, hooks)
	if err == nil {
		clear(batch.createdFolders)
		return nil
	}
	if unrestored := batch.restore(); len(unrestored) > 0 {
		return &UnrestoredError{err, unrestored}
	}
	if hooks.OnRestored != nil {
		if cleanupErr := hooks.OnRestored(); cleanupErr != nil {
			// Only the original error determines the command's exit code.
			return fmt.Errorf("%w\nFiles restored, but updating the reversal receipt failed (%v).", err, cleanupErr)
		}
	}
	return err
}

type batch struct {
	staged         []*stagedEdit
	written        []*stagedEdit
	createdFolders map[string]os.FileInfo
}

func (b *batch) write(edits []Edit, hooks BatchHooks) error {
	for _, edit := range edits {
		if err := b.stage(edit); err != nil {
			return err
		}
	}
	if hooks.BeforeWrite != nil {
		if err := hooks.BeforeWrite(); err != nil {
			return err
		}
	}
	for _, staged := range b.staged {
		if err := WithTargetClaim(staged.File, func() error { return b.commit(staged) }); err != nil {
			return err
		}
	}
	if hooks.OnCommit != nil {
		return hooks.OnCommit()
	}
	return nil
}

func stagedName(file string) string {
	// A fixed-length name also fits when the target name is near the filesystem limit.
	return filepath.Join(filepath.Dir(file), ".loadwise-"+randomUUID()+".tmp")
}

// stage registers each temporary before writing it, so cleanup also covers a partial write.
func (b *batch) stage(edit Edit) error {
	if err := requireCurrentTarget(edit.File, edit.Before); err != nil {
		return err
	}
	staged := &stagedEdit{Edit: edit, temporary: stagedName(edit.File), backup: stagedName(edit.File)}
	mode := os.FileMode(newFileMode)
	if edit.Before == nil {
		if err := b.createParentFolders(filepath.Dir(edit.File)); err != nil {
			return err
		}
	} else {
		if err := requireWritable(edit.File); err != nil {
			return err
		}
		ownership, err := ownershipOf(edit.File)
		if err != nil {
			return err
		}
		staged.ownership, mode = &ownership, ownerOnly
	}
	b.staged = append(b.staged, staged)
	if edit.After != nil {
		if err := writeStagedFile(staged.temporary, *edit.After, mode, staged.ownership); err != nil {
			return err
		}
	}
	if edit.Before == nil {
		return nil
	}
	// A concurrent edit or a full disk can prevent us from recreating the original during rollback.
	return writeStagedFile(staged.backup, *edit.Before, ownerOnly, &fileOwnership{mode: ownerOnly})
}

// writeStagedFile creates the staged file empty and checks that it resolves where it was named before it receives any
// text: a folder swapped for a link would put it, and the fix text, outside the project. final sets the exact bits the
// umask would narrow, and the owner.
func writeStagedFile(temporary, text string, mode os.FileMode, final *fileOwnership) (failure error) {
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() { failure = errors.Join(failure, file.Close()) }()
	real, err := RealTarget(temporary)
	if err != nil {
		return err
	}
	if real != temporary {
		return changedWhileApplying(temporary)
	}
	if _, err := file.WriteString(text); err != nil {
		return err
	}
	if final != nil {
		if err := applyOwnership(file, *final); err != nil {
			return err
		}
	}
	return file.Sync()
}

func requireCurrentTarget(file string, expected *string) error {
	real, err := RealTarget(file)
	if err != nil {
		return err
	}
	if real != file {
		return changedWhileApplying(file)
	}
	current, err := CurrentText(file)
	if err != nil {
		return err
	}
	if (current == nil) != (expected == nil) || current != nil && *current != *expected {
		return changedWhileApplying(file)
	}
	return nil
}

func requireSingleLinkTarget(file string, expected *string, action string) error {
	if err := requireCurrentTarget(file, expected); err != nil {
		return err
	}
	identity, err := identityOfPath(file)
	if err != nil {
		return err
	}
	if identity.links != 1 {
		return UsageError("Refusing to " + action + " a hard-linked file: " + file)
	}
	return nil
}

func requireWritable(file string) error {
	err := writeAccess(file)
	if err != nil && readOnlyTarget(err) {
		return UsageError("Cannot write " + file + ": it is read-only. No files changed.")
	}
	return err
}

// commit puts one staged edit in place. The caller holds the target's claim.
func (b *batch) commit(staged *stagedEdit) error {
	switch {
	case staged.Before == nil:
		if err := requireCurrentTarget(staged.File, nil); err != nil {
			return err
		}
		linked, err := publishNewFile(staged.temporary, staged.File)
		if err != nil {
			return err
		}
		b.written = append(b.written, staged)
		if linked {
			// Drop the staged name at once: later fixes refuse a file with two names. A failure here rolls the run back.
			return UnlinkWithRetry(staged.temporary, nil)
		}
		return nil
	case staged.After == nil:
		check := func() error { return requireSingleLinkTarget(staged.File, staged.Before, "remove") }
		if err := check(); err != nil {
			return err
		}
		if err := UnlinkWithRetry(staged.File, check); err != nil {
			return err
		}
	default:
		check := func() error { return requireSingleLinkTarget(staged.File, staged.Before, "replace") }
		if err := RenameWithRetry(staged.temporary, staged.File, check); err != nil {
			return err
		}
	}
	b.written = append(b.written, staged)
	return nil
}

// publishNewFile makes a staged file appear under its name. A hard link makes the complete file appear at once and
// never replaces an existing one; the exclusive copy used where links are unavailable does not replace one either. It
// reports whether the file was linked.
func publishNewFile(temporary, file string) (bool, error) {
	err := linkFile(temporary, file)
	if err == nil {
		return true, nil
	}
	if !linksUnavailable(err) {
		return false, err
	}
	return false, copyExclusive(temporary, file)
}

func copyExclusive(from, to string) error {
	source, err := openNoFollow(from, false)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	target, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	created, identityErr := identityOfOpenFile(target)
	_, copyErr := io.Copy(target, source)
	if err := errors.Join(identityErr, copyErr, target.Sync(), target.Close()); err != nil {
		if identityErr == nil && stillNames(to, created) {
			_ = os.Remove(to)
		}
		return err
	}
	return nil
}

// restore puts the written files back, the last one first, and names those it could not.
func (b *batch) restore() []string {
	var unrestored []string
	for _, staged := range slices.Backward(b.written) {
		err := WithTargetClaim(staged.File, func() error { return restoreEdit(staged) })
		if err == nil {
			continue
		}
		staged.keepBackup = staged.Before != nil
		description := staged.File
		if staged.keepBackup {
			description = fmt.Sprintf("%s (original saved at %s)", staged.File, staged.backup)
		}
		unrestored = append(unrestored, description)
	}
	return unrestored
}

func restoreEdit(staged *stagedEdit) error {
	stillApplied := func() error { return requireCurrentTarget(staged.File, staged.After) }
	if err := stillApplied(); err != nil {
		return err
	}
	if staged.Before == nil {
		return UnlinkWithRetry(staged.File, stillApplied)
	}
	return restoreBackup(staged, stillApplied)
}

// restoreBackup uses the backup as the replacement, which also works when the disk is full. It stays private when
// publication fails.
func restoreBackup(staged *stagedEdit, stillApplied func() error) error {
	file, err := openNoFollow(staged.backup, true)
	if err != nil {
		return err
	}
	defer file.Close()
	if !matchesOpenFile(staged.backup, file) {
		return errors.New("Backup changed while restoring fixes: " + staged.backup)
	}
	if err := requireCurrentTarget(staged.backup, staged.Before); err != nil {
		return err
	}
	if staged.ownership != nil {
		if err := applyOwnership(file, *staged.ownership); err != nil {
			return err
		}
	}
	if staged.After == nil {
		_, err = publishNewFile(staged.backup, staged.File)
	} else {
		err = RenameWithRetry(staged.backup, staged.File, stillApplied)
	}
	if err != nil {
		return errors.Join(err, applyOwnership(file, fileOwnership{mode: ownerOnly}))
	}
	return nil
}

// createParentFolders creates the missing folders above a new file, outermost first, and remembers each.
func (b *batch) createParentFolders(directory string) error {
	var missing []string
	for current := directory; ; current = filepath.Dir(current) {
		_, err := os.Lstat(current)
		if err == nil {
			break
		}
		if !errors.Is(err, iofs.ErrNotExist) {
			return err
		}
		missing = append(missing, current)
		if filepath.Dir(current) == current {
			break
		}
	}
	for _, folder := range slices.Backward(missing) {
		err := os.Mkdir(folder, newFolderMode)
		if errors.Is(err, iofs.ErrExist) {
			// Another writer made it meanwhile, so it is not ours to remove.
			continue
		}
		if err != nil {
			return err
		}
		info, err := os.Lstat(folder)
		if err != nil {
			return err
		}
		b.createdFolders[folder] = info
	}
	return nil
}

func (b *batch) cleanUp() {
	for _, staged := range b.staged {
		if staged.After != nil {
			removeStagedFile(staged.temporary)
		}
		if staged.Before != nil && !staged.keepBackup {
			removeStagedFile(staged.backup)
		}
	}
	b.removeEmptyFolders()
}

func removeStagedFile(file string) {
	if err := removeFile(file); err != nil && !errors.Is(err, iofs.ErrNotExist) {
		fmt.Fprintln(os.Stderr, system.TerminalSafe("Could not remove "+file+": "+err.Error()))
	}
}

// removeEmptyFolders removes the folders a failed batch made, the deepest first. It keeps folders in use by
// concurrent writers or holding rollback backups.
func (b *batch) removeEmptyFolders() {
	folders := make([]string, 0, len(b.createdFolders))
	for folder := range b.createdFolders {
		folders = append(folders, folder)
	}
	slices.SortFunc(folders, func(left, right string) int { return len(right) - len(left) })
	for _, folder := range folders {
		current, err := os.Lstat(folder)
		if err != nil || !current.IsDir() || !os.SameFile(current, b.createdFolders[folder]) {
			continue
		}
		if real, err := RealTarget(folder); err == nil && real == folder {
			// A folder that is not empty stays: Remove refuses it.
			_ = os.Remove(folder)
		}
	}
}
