package fixwrite

// Exclusive files, file claims and the reversal lock: the claim a process holds on a file while it replaces it. The
// names are fixed, so every Loadwise process excludes the others.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// fileIdentity tells one file from another that took its name.
type fileIdentity struct {
	device, file, links uint64
	size                int64
	regular             bool
}

func (identity fileIdentity) isSameFile(other fileIdentity) bool {
	return identity.device == other.device && identity.file == other.file
}

// matchesOpenFile is true while path still names the open file, and nothing else does.
func matchesOpenFile(path string, file *os.File) bool {
	opened, err := identityOfOpenFile(file)
	return err == nil && opened.links == 1 && stillNames(path, opened)
}

func stillNames(path string, identity fileIdentity) bool {
	current, err := identityOfPath(path)
	return err == nil && current.regular && current.links == 1 && current.isSameFile(identity)
}

const ownerOnly = 0o600

// writeClaimText is a variable so that a test can make the write of a claim fail.
var writeClaimText = (*os.File).WriteString

// createExclusiveFile creates path with contents. A failed write must never clean up a replacement that took the
// original name.
func createExclusiveFile(path, contents string) (failure error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, ownerOnly)
	if err != nil {
		return err
	}
	created, err := identityOfOpenFile(file)
	if err == nil {
		err = writeNewFile(path, contents, file)
	}
	// Windows does not remove a file that is still open.
	if err = errors.Join(err, file.Close()); err == nil {
		return nil
	}
	if stillNames(path, created) {
		_ = os.Remove(path)
	}
	return err
}

func writeNewFile(path, contents string, file *os.File) error {
	changed := errors.New("File changed during creation: " + path)
	if !matchesOpenFile(path, file) {
		return changed
	}
	if _, err := writeClaimText(file, contents); err != nil {
		return err
	}
	if !matchesOpenFile(path, file) {
		return changed
	}
	return nil
}

// ClaimBusyError says another process works on the same file.
type ClaimBusyError struct{ Claim string }

func (busy *ClaimBusyError) Error() string {
	return "Another Loadwise operation is already in progress. If no other Loadwise run is active, delete its claim file " +
		busy.Claim + " and retry."
}

var claimOwnerName = regexp.MustCompile(`^([1-9]\d*)-[0-9a-f-]{36}\.lock$`)

const maxClaimOwnerBytes = 64

// requireDeadOwner fails unless owner names a process that is gone. A live process can pause indefinitely, so an
// ambiguous process number is left to the operator.
func requireDeadOwner(owner, claim string) error {
	match := claimOwnerName.FindStringSubmatch(owner)
	if match == nil {
		return &ClaimBusyError{claim}
	}
	pid, err := strconv.ParseInt(match[1], 10, 32)
	if err != nil || processExists(int(pid)) {
		return &ClaimBusyError{claim}
	}
	return nil
}

// claimOwner is the owner a claim file names; false without one. The file is removed when releaseIfOwnedBy is its owner.
func claimOwner(claim, releaseIfOwnedBy string) (owner string, found bool, failure error) {
	named, err := identityOfPath(claim)
	if errors.Is(err, iofs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	busy := &ClaimBusyError{claim}
	if !named.regular || named.size > maxClaimOwnerBytes || named.links != 1 {
		return "", false, busy
	}
	file, err := openNoFollow(claim, false)
	if err != nil {
		return "", false, err
	}
	owner, opened, err := readClaim(file)
	if err = errors.Join(err, file.Close()); err != nil {
		return "", false, err
	}
	if !opened.regular || !opened.isSameFile(named) || opened.links != 1 || int64(len(owner)) != named.size || opened.size != named.size {
		return "", false, busy
	}
	if releaseIfOwnedBy != "" && owner == releaseIfOwnedBy && stillNames(claim, opened) {
		if err := os.Remove(claim); err != nil && !errors.Is(err, iofs.ErrNotExist) {
			return "", false, err
		}
	}
	return owner, true, nil
}

func readClaim(file *os.File) (string, fileIdentity, error) {
	opened, err := identityOfOpenFile(file)
	if err != nil {
		return "", opened, err
	}
	contents, err := io.ReadAll(io.LimitReader(file, maxClaimOwnerBytes+1))
	return string(contents), opened, err
}

func acquireClaim(claim string) (string, error) {
	owner := strconv.Itoa(os.Getpid()) + "-" + randomUUID() + ".lock"
	return owner, createExclusiveFile(claim, owner)
}

func removeDeadClaim(claim, owner, recovery string) error {
	collector, err := acquireClaim(recovery)
	if err != nil {
		return err
	}
	_, _, removeErr := claimOwner(claim, owner)
	_, _, releaseErr := claimOwner(recovery, collector)
	return errors.Join(removeErr, releaseErr)
}

// reclaimDeadOwner removes a claim a dead process left. A collector can itself crash, so the whole chain is verified,
// then reclaimed from the last collector inward.
func reclaimDeadOwner(claim string) error {
	type staleClaim struct{ owner, claim, recovery string }
	var chain []staleClaim
	for target := claim; ; {
		owner, found, err := claimOwner(target, "")
		if err != nil {
			return err
		}
		if !found {
			break
		}
		if err := requireDeadOwner(owner, target); err != nil {
			return err
		}
		if slices.ContainsFunc(chain, func(entry staleClaim) bool { return entry.owner == owner }) {
			return &ClaimBusyError{target}
		}
		recovery := filepath.Join(filepath.Dir(claim), ".loadwise-recover-"+owner)
		chain = append(chain, staleClaim{owner, target, recovery})
		target = recovery
	}
	for _, entry := range slices.Backward(chain) {
		if err := removeDeadClaim(entry.claim, entry.owner, entry.recovery); err != nil {
			return err
		}
	}
	return nil
}

// WithFileClaim runs run while this process holds the claim file named name in directory.
func WithFileClaim(directory, name string, run func() error) error {
	claim := filepath.Join(directory, name)
	var owner string
	// Windows refuses access to a claim that another run is just removing.
	err := retryTransientErrors(func() (err error) {
		if err = reclaimDeadOwner(claim); errors.Is(err, iofs.ErrNotExist) {
			return &ClaimBusyError{claim}
		}
		if err == nil {
			// A missing folder is reported as it is: exclusive creation cannot lose an earlier claim.
			owner, err = acquireClaim(claim)
		}
		return err
	})
	if errors.Is(err, iofs.ErrExist) {
		return &ClaimBusyError{claim}
	}
	if err != nil {
		return err
	}
	runErr := run()
	err = retryTransientErrors(func() error {
		_, _, err := claimOwner(claim, owner)
		return err
	})
	if err != nil && runErr == nil {
		return err
	}
	return runErr
}

// WithReversalLock is withReversalLock: the claim of one fix run, or of one file, in directory.
func WithReversalLock(directory, runID string, run func() error) error {
	prefix := runID + ".reversal-"
	current := prefix + "active.lock"
	return WithFileClaim(directory, current, func() error {
		// Older clients publish their PID claims directly in the project folder.
		entries, err := os.ReadDir(directory)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			owner, legacy := strings.CutPrefix(name, prefix)
			if !legacy || name == current {
				continue
			}
			peer := filepath.Join(directory, name)
			if err := requireDeadOwner(owner, peer); err != nil {
				return err
			}
			if err := os.Remove(peer); err != nil && !errors.Is(err, iofs.ErrNotExist) {
				return err
			}
		}
		return run()
	})
}

func changedWhileApplying(file string) error {
	return errors.New("File changed while applying fixes: " + file)
}

// WithTargetClaim holds the same claim across the final content check and the replacement in competing Loadwise runs.
func WithTargetClaim(file string, write func() error) error {
	directory := filepath.Dir(file)
	real, err := RealTarget(directory)
	if err != nil {
		return err
	}
	if real != directory {
		return changedWhileApplying(file)
	}
	key := sha256.Sum256([]byte(system.FileKey(file)))
	return WithReversalLock(directory, ".loadwise-"+hex.EncodeToString(key[:]), write)
}
