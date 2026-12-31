package watch

// test/shared/agent/editor-signal.test.ts.

import (
	"os"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

func signalFolder(t *testing.T, root string) string {
	t.Helper()
	directory, ok := checkrun.EditorSignalDirectory(root, os.Getenv)
	if !ok {
		t.Fatal("no signal folder")
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	return directory
}

func registrations(directory string) int { return len(checkrun.RegisteredEditorSignals(directory)) }

func TestSignalFolderGoesWithTheLastListener(t *testing.T) {
	root := t.TempDir()
	directory := signalFolder(t, root)
	first := listenForEditorRefresh(root, os.Getenv, func() {})
	second := listenForEditorRefresh(root, os.Getenv, func() {})
	if count := registrations(directory); count != 2 {
		t.Fatal("registrations", count)
	}
	first.close()
	if count := registrations(directory); count != 1 {
		t.Fatal("the folder stays for the other listener", count)
	}
	second.close()
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatal("the folder is left behind")
	}
}

func TestSurvivingListenersKeepReceivingRequests(t *testing.T) {
	root := t.TempDir()
	directory := signalFolder(t, root)
	requests := [2]chan struct{}{}
	for index := range requests {
		received := make(chan struct{}, 8)
		requests[index] = received
		listener := listenForEditorRefresh(root, os.Getenv, func() { received <- struct{}{} })
		defer listener.close()
	}
	closing := listenForEditorRefresh(root, os.Getenv, func() {})
	for round := range 2 {
		for _, signal := range checkrun.RegisteredEditorSignals(directory) {
			os.Remove(signal)
		}
		if round == 0 {
			closing.close()
		}
		for index, received := range requests {
			select {
			case <-received:
			case <-time.After(20 * time.Second):
				t.Fatal("round", round, "listener", index, "heard nothing")
			}
		}
		if count := registrations(directory); count != 2 {
			t.Fatal("registrations", count)
		}
	}
}
