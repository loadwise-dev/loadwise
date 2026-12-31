package checkrun

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const (
	deadOwner = "999999999-12345678-1234-1234-1234-123456789012.lock"
	leftover  = `{"version":1,"pillars":{}}`
)

func claimedBaseline(t *testing.T, owner string) (string, string) {
	t.Helper()
	file := filepath.Join(writeProject(t, map[string]string{defaultBaselineFileName: leftover}), defaultBaselineFileName)
	_, claim, err := baselineClaim(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claim, []byte(owner), 0o600); err != nil {
		t.Fatal(err)
	}
	return file, claim
}

func unchanged(document *jsv.Object) (*jsv.Object, error) { return document, nil }

func TestRefreshBaselineReclaimsTheClaimOfADeadProcess(t *testing.T) {
	file, claim := claimedBaseline(t, deadOwner)
	if err := refreshBaseline(file, unchanged); err != nil {
		t.Fatal(err)
	}
	left, err := filepath.Glob(filepath.Join(filepath.Dir(claim), ".loadwise-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("claim files left behind: %v %v", left, err)
	}
}

func TestRefreshBaselineKeepsTheClaimOfAnotherOwner(t *testing.T) {
	// The test process stands for a live one; a text that names no process is not known to be dead either.
	live := strconv.Itoa(os.Getpid()) + "-12345678-1234-1234-1234-123456789012.lock"
	for _, owner := range []string{live, "someone else"} {
		file, claim := claimedBaseline(t, owner)
		err := refreshBaseline(file, unchanged)
		want := "Another Loadwise operation is already in progress. If no other Loadwise run is active, delete its claim file " +
			claim + " and retry."
		if message, unexpected := baselineMessage(err); unexpected != nil || !strings.EqualFold(message, want) {
			t.Errorf("claim of %q: %v", owner, err)
		}
		if kept, err := os.ReadFile(claim); err != nil || string(kept) != owner {
			t.Errorf("the claim of %q changed: %q %v", owner, kept, err)
		}
	}
}
