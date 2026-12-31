package lwconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// JavaScript's parser would accept this text, so the policy must not be called invalid JSON.
func TestAPolicyNestedPastTheLimitIsNamed(t *testing.T) {
	const depth = 200_000
	filename := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(filename, []byte(strings.Repeat("[", depth)+strings.Repeat("]", depth)), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "Cannot load query policy " + filename + ": Query policy file is nested too deeply to read."
	if _, err := LoadQueryPolicy(filename); err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
	if _, err := ReadPolicyFile(filename); err == nil || err.Error() != filename+" is nested too deeply to read." {
		t.Errorf("maintainability policy: got %v", err)
	}
}
