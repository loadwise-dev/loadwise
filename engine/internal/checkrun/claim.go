package checkrun

// The claim that guards a baseline while it is rewritten: withFileClaim of lib/shared/system/file-claim.ts and
// refreshBaseline of lib/shared/reporting/baseline.ts. The Node CLI's fixes take the same claim.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// claimRetryDelays is lockRetryDelaysMs.
var claimRetryDelays = []time.Duration{10, 20, 40, 80, 160, 320}

var claimOwnerName = regexp.MustCompile(`^(\d+)-[0-9a-f-]{36}\.lock$`)

const maxClaimOwnerBytes = 64
const baselineDirectoryMode = 0o755

// claimBusy is FileClaimBusy.
type claimBusy struct{ claim string }

func (busy *claimBusy) Error() string {
	return "Another Loadwise operation is already in progress. If no other Loadwise run is active, delete its claim file " +
		busy.claim + " and retry."
}

// baselineClaim is the file a baseline is written to and the claim that guards it.
func baselineClaim(file string) (string, string, error) {
	target, err := fixwrite.RealTarget(file)
	if err != nil {
		return "", "", err
	}
	key := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		key = jskit.ToLowerCase(key)
	}
	sum := sha256.Sum256([]byte(key))
	return target, filepath.Join(filepath.Dir(target), ".loadwise-"+hex.EncodeToString(sum[:])+".reversal-active.lock"), nil
}

// refreshBaseline reads the latest document and replaces it under the file's claim. Every failure is one a checker
// prints as its own.
func refreshBaseline(file string, update func(*jsv.Object) (*jsv.Object, error)) error {
	target, claim, err := baselineClaim(file)
	if err != nil {
		return unwritableBaseline(file, err)
	}
	if err := os.MkdirAll(filepath.Dir(target), baselineDirectoryMode); err != nil {
		return unwritableBaseline(file, err)
	}
	owner := ""
	for attempt := 0; ; attempt++ {
		owner, err = takeClaim(claim)
		var busy *claimBusy
		if !errors.As(err, &busy) || attempt >= len(claimRetryDelays) {
			break
		}
		time.Sleep(claimRetryDelays[attempt] * time.Millisecond)
	}
	if err != nil {
		return unwritableBaseline(file, err)
	}
	defer releaseClaim(claim, owner)
	document, err := readBaseline(file, target)
	if err != nil {
		return err
	}
	updated, err := update(document)
	if err != nil {
		return err
	}
	if err := fixwrite.WriteFileAtomic(target, jsv.MustStringify(updated, 2)+"\n", nil); err != nil {
		return unwritableBaseline(file, err)
	}
	return nil
}

// takeClaim creates the claim file, first removing one a dead process left behind.
func takeClaim(claim string) (string, error) {
	err := reclaimDeadOwner(claim)
	if err == nil {
		var owner string
		if owner, err = acquireClaim(claim); err == nil {
			return owner, nil
		}
	}
	if errors.Is(err, iofs.ErrExist) {
		return "", &claimBusy{claim}
	}
	return "", err
}

// claimOwner is the name that tells whether the claiming process still runs.
func claimOwner() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(random[:])
	return fmt.Sprintf("%d-%s-%s-%s-%s-%s.lock", os.Getpid(), id[:8], id[8:12], id[12:16], id[16:20], id[20:]), nil
}

func acquireClaim(claim string) (string, error) {
	owner, err := claimOwner()
	if err != nil {
		return "", err
	}
	handle, err := os.OpenFile(claim, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = handle.WriteString(owner)
	if err = errors.Join(err, handle.Close()); err != nil {
		return "", errors.Join(err, os.Remove(claim))
	}
	return owner, nil
}

// currentOwner is the owner a claim file names; false without one.
func currentOwner(claim string) (string, bool, error) {
	info, err := observed.Lstat(claim)
	if errors.Is(err, iofs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxClaimOwnerBytes {
		return "", false, &claimBusy{claim}
	}
	if links, err := linkCount(claim); err != nil || links != 1 {
		return "", false, &claimBusy{claim}
	}
	contents, err := observed.ReadFile(claim)
	if err != nil {
		return "", false, err
	}
	return string(contents), true, nil
}

func releaseClaim(claim, owner string) {
	if current, found, err := currentOwner(claim); err == nil && found && current == owner {
		os.Remove(claim)
	}
}

// reclaimDeadOwner: a collector can itself crash, so the whole chain is verified, then reclaimed from the last
// collector inward.
func reclaimDeadOwner(claim string) error {
	type stale struct{ owner, claim, recovery string }
	var chain []stale
	for target := claim; ; {
		owner, found, err := currentOwner(target)
		if err != nil {
			return err
		}
		if !found {
			break
		}
		match := claimOwnerName.FindStringSubmatch(owner)
		if match == nil || ownsLiveProcess(match[1]) ||
			slices.ContainsFunc(chain, func(entry stale) bool { return entry.owner == owner }) {
			return &claimBusy{target}
		}
		recovery := filepath.Join(filepath.Dir(claim), ".loadwise-recover-"+owner)
		chain = append(chain, stale{owner, target, recovery})
		target = recovery
	}
	for _, entry := range slices.Backward(chain) {
		if err := removeDeadClaim(entry.claim, entry.owner, entry.recovery); err != nil {
			return err
		}
	}
	return nil
}

func removeDeadClaim(claim, owner, recovery string) error {
	collector, err := acquireClaim(recovery)
	if err != nil {
		return err
	}
	defer releaseClaim(recovery, collector)
	current, found, err := currentOwner(claim)
	if err != nil || !found || current != owner {
		return err
	}
	return os.Remove(claim)
}

func ownsLiveProcess(digits string) bool {
	pid, err := strconv.ParseInt(digits, 10, 32)
	// Zero names this process's own group, and a number no process can have is not known to be dead.
	return err != nil || pid == 0 || processExists(int(pid))
}
