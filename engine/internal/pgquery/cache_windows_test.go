package pgquery

import (
	"os/exec"
	"testing"
)

// openToOthers lets every ordinary account of the machine modify the folder and what is made in it, as a profile
// does that is shared with the account of a sandbox.
func openToOthers(t *testing.T, directory string) {
	t.Helper()
	if output, err := exec.Command("icacls", directory, "/grant", "*S-1-5-32-545:(OI)(CI)(M)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v: %s", err, output)
	}
}
