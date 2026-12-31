package editorserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestKotlinCountsAsAnInputOnlyForReliability(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "nested", "work.kts")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("fun work() = Unit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, reliability := range []bool{false, true} {
		inputs, err := probeWorkspaceFiles(t.Context(), root, reliability)
		if err != nil || !inputs.hasSource || inputs.hasReliabilityPolyglot != reliability {
			t.Errorf("reliability %v: %+v, %v", reliability, inputs, err)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := probeWorkspaceFiles(cancelled, root, true); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled walk returned %v", err)
	}
}
