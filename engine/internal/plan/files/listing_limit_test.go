package files

import (
	"os/exec"
	"testing"
)

func TestAListingOverItsLimitIsRefused(t *testing.T) {
	directory := t.TempDir()
	if output, err := exec.Command("git", "init", "-q", directory).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	const limit = 5
	result := spawnGit(directory, []string{"rev-parse", "--show-toplevel"}, limit)
	if result.err == nil || result.status != -1 || len(result.stdout) > limit {
		t.Errorf("status %d, %d bytes, error %v", result.status, len(result.stdout), result.err)
	}
}
