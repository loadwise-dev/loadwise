package system

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestProbeFailureReadsAMissingWorkingDirectoryAsMissingGit(t *testing.T) {
	failure := errors.New("probe failed")
	missing := filepath.Join(t.TempDir(), "gone")

	if result := probeFailure(failure, missing, true); !result.NotFound || errors.Is(result.Error, failure) {
		t.Errorf("missing directory: %+v, want git reported missing", result)
	}
	for _, result := range []GitResult{probeFailure(failure, missing, false), probeFailure(failure, t.TempDir(), true)} {
		if result.NotFound || !errors.Is(result.Error, failure) {
			t.Errorf("failed probe: %+v, want the probe's own error", result)
		}
	}
}
