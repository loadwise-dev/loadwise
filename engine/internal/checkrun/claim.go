package checkrun

// The claim that guards a baseline while it is rewritten, so that two Loadwise processes never rewrite it at once.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// claimRetryDelays is lockRetryDelaysMs.
var claimRetryDelays = []time.Duration{10, 20, 40, 80, 160, 320}

const baselineDirectoryMode = 0o755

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
	entered := false
	rewrite := func() error {
		entered = true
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
	for attempt := 0; ; attempt++ {
		err = fixwrite.WithFileClaim(filepath.Dir(claim), filepath.Base(claim), rewrite)
		var busy *fixwrite.ClaimBusyError
		if entered || !errors.As(err, &busy) || attempt >= len(claimRetryDelays) {
			break
		}
		time.Sleep(claimRetryDelays[attempt] * time.Millisecond)
	}
	// A failure inside the claim is already worded; one of taking it is not.
	if err != nil && !entered {
		return unwritableBaseline(file, err)
	}
	return err
}
