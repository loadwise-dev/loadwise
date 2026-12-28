package plan

import (
	"runtime"
	"testing"
)

// Case of test/reliability/standalone-sources.test.ts: an excluded file stays excluded however the file system
// compares names.
func TestStandaloneExclusionsFollowTheFileCasePolicy(t *testing.T) {
	run := &sourceRun{cwd: t.TempDir()}
	ignoresCase := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	if same := run.standaloneKey("SCRIPT.js") == run.standaloneKey("script.js"); same != ignoresCase {
		t.Errorf("SCRIPT.js and script.js share a key: %v", same)
	}
}
