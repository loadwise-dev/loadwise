// Package fixwrite is the write side of a fix and of the files Loadwise edits for people: atomic writes, claims and
// bounded reads. It goes to the operating system directly (rename, lstat, readlink, realpath), so scans, which read
// through their own file system, do not use it.
package fixwrite

// Atomic file writes: a file is replaced whole or left as it was.

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Writes user files (AGENTS.md, CLAUDE.md, the pre-commit hook, baselines) so a crash or a full disk leaves either
// the old text or the new text, never half of it. This is the write side of a fix: it goes to the operating system
// directly, because the virtual file system has no rename or hard-link count and no program job writes.

var transientFileErrors = map[string]bool{"EPERM": true, "EACCES": true, "EBUSY": true}

var retryDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond}

// Variables, so that tests can make a step fail or change a file between two steps.
var (
	// Rename puts a finished file in place.
	Rename     = os.Rename
	removeFile = os.Remove
	linkFile   = os.Link
)

const maximumFilenameBytes = 255

// Permission bits kept from a mode: the `& 0o7777` of the TS.
const permissionBits = 0o7777

// retryTransientErrors: Windows can briefly refuse to rename or remove a file that another process, such as a virus
// scanner, has open.
func retryTransientErrors(operation func() error) error {
	for attempt := 0; ; attempt++ {
		err := operation()
		if err == nil {
			return nil
		}
		code := system.ErrorCode(err)
		if code != "" && transientFileErrors[code] && attempt < len(retryDelays) {
			time.Sleep(retryDelays[attempt])
			continue
		}
		return err
	}
}

// RenameWithRetry renames `from` to `to`; `assertStillReplaceable` runs before every attempt and returns an error to
// keep the file.
func RenameWithRetry(from string, to string, assertStillReplaceable func() error) error {
	return retryTransientErrors(func() error {
		if assertStillReplaceable != nil {
			if err := assertStillReplaceable(); err != nil {
				return err
			}
		}
		return Rename(from, to)
	})
}

// UnlinkWithRetry: the file can change during a backoff, so `assertStillRemovable` runs before every retry and
// returns an error to keep it.
func UnlinkWithRetry(filename string, assertStillRemovable func() error) error {
	retrying := false
	return retryTransientErrors(func() error {
		if retrying && assertStillRemovable != nil {
			if err := assertStillRemovable(); err != nil {
				return err
			}
		}
		retrying = true
		return removeFile(filename)
	})
}

// WriteFileAtomic: `mode` sets the file's permissions; without it (nil) a replaced file keeps its own.
func WriteFileAtomic(filename string, text string, mode *int) error {
	// Renaming over a symlink would replace the link itself, so write where it points, also when the
	// link's target does not exist yet.
	var target string
	if resolved, err := realpath(filename); err == nil {
		target = resolved
	} else {
		resolved, err := RealTarget(filename)
		if err != nil {
			return err
		}
		target = resolved
	}
	return writeResolvedFileAtomic(target, text, mode, nil)
}

// writeResolvedFileAtomic: fix targets have already been resolved and authorized. An in-place write would update
// each name. The TS takes `modeOrAssert`; here the mode and the assertion are separate parameters.
func writeResolvedFileAtomic(target string, text string, mode *int, assertStillReplaceable func() error) error {
	existing, statErr := os.Lstat(target)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	hasExisting := statErr == nil
	if hasExisting && isLink(target) {
		return errors.New("Refusing to replace a symbolic link: " + target)
	}
	if hasExisting && hardLinkCount(target, existing) > 1 {
		return errors.New("Refusing to write a hard-linked file: " + target)
	}
	if mode == nil && hasExisting {
		existingMode := int(existing.Mode().Perm())
		mode = &existingMode
	}
	return replaceFileAtomic(target, text, mode, assertStillReplaceable)
}

// TemporarySibling is a hidden, uniquely named file beside `file`, so the final rename stays on one filesystem.
func TemporarySibling(file string) string {
	id := randomUUID()
	name := fmt.Sprintf(".%s.%s.tmp", filepath.Base(file), id)
	// Short names identify abandoned editor and cache writes. Long names still need room for the UUID.
	temporary := name
	if len(name) > maximumFilenameBytes {
		temporary = fmt.Sprintf(".loadwise-%s.tmp", id)
	}
	return filepath.Join(filepath.Dir(file), temporary)
}

// randomUUID is crypto.randomUUID(): a version 4 UUID.
func randomUUID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic(err)
	}
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}

func replaceFileAtomic(target string, text string, mode *int, assertStillReplaceable func() error) (failure error) {
	temporary := TemporarySibling(target)
	permission := os.FileMode(0o666)
	if mode != nil {
		permission = 0o600
	}
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, permission)
	if err != nil {
		return err
	}
	defer func() {
		if failure != nil {
			// Cleanup must not mask the original write or rename failure.
			_ = UnlinkWithRetry(temporary, nil)
		}
	}()
	if err := writeAndSync(file, text, mode); err != nil {
		return err
	}
	return RenameWithRetry(temporary, target, assertStillReplaceable)
}

// writeAndSync writes the text, applies the mode and flushes, and always closes the descriptor.
func writeAndSync(file *os.File, text string, mode *int) (failure error) {
	defer func() {
		if closeErr := file.Close(); failure == nil {
			failure = closeErr
		}
	}()
	if _, err := file.WriteString(text); err != nil {
		return err
	}
	if mode != nil {
		if err := file.Chmod(os.FileMode(*mode & permissionBits)); err != nil {
			return err
		}
	}
	return file.Sync()
}
