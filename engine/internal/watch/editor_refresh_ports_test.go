package watch

// The cases of the former TypeScript editor-signal tests that editor_test.go does not cover.

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/editorsetup"
)

func TestAListenerAcknowledgesRepeatedRefreshes(t *testing.T) {
	root := t.TempDir()
	signalFolder(t, root)
	requests := make(chan struct{}, 8)
	listener := listenForEditorRefresh(root, os.Getenv, func() { requests <- struct{}{} })
	defer listener.close()
	check := &editorsetup.Env{
		SignalDirectory:   func(folder string) (string, bool) { return checkrun.EditorSignalDirectory(folder, os.Getenv) },
		RegisteredSignals: checkrun.RegisteredEditorSignals,
	}
	for round := range 2 {
		if hint := check.SetupHint(root, time.Time{}, true); hint != "" {
			t.Fatal("round", round, "the check was not acknowledged:", hint)
		}
		select {
		case <-requests:
		case <-time.After(20 * time.Second):
			t.Fatal("round", round, "the listener heard nothing")
		}
	}
}

// linkFolder links name to target; Windows without the symbolic link privilege gets a junction.
func linkFolder(t *testing.T, target, name string) {
	t.Helper()
	err := os.Symlink(target, name)
	if err != nil && runtime.GOOS == "windows" {
		err = exec.Command("cmd", "/c", "mklink", "/J", name, target).Run()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(name) })
}

func TestALinkedSignalFolderIsLeftAlone(t *testing.T) {
	root, target := t.TempDir(), t.TempDir()
	marker := filepath.Join(target, "watch-"+strings.Repeat("0", 32))
	write(t, marker, "outside")
	directory := signalFolder(t, root)
	linkFolder(t, target, directory)
	if signals := checkrun.RegisteredEditorSignals(directory); len(signals) != 0 {
		t.Error("signals behind the link:", signals)
	}
	if listener := listenForEditorRefresh(root, os.Getenv, func() {}); listener != nil {
		listener.close()
		t.Error("a listener registered through the link")
	}
	entries, err := os.ReadDir(target)
	if content, readError := os.ReadFile(marker); err != nil || readError != nil || len(entries) != 1 || string(content) != "outside" {
		t.Error("the linked folder changed", entries, err, readError)
	}
}
