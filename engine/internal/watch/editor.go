package watch

// agent/editor-signal.ts: a terminal check asks the editor's watch to scan again by deleting the file it registered
// in a private temp folder. The watch registers again at once, which is how the check knows it was heard.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// registrationPollInterval is well within the second a check waits for the registration to come back.
const registrationPollInterval = 100 * time.Millisecond

type refreshListener struct {
	stop chan struct{}
	done chan struct{}
}

func (l *refreshListener) close() {
	if l == nil {
		return
	}
	close(l.stop)
	<-l.done
}

func registerSignal(directory, file string) bool {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return false
	}
	info, err := observed.Lstat(directory)
	if err != nil || !checkrun.PrivateDirectory(info) {
		return false
	}
	registration, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	return registration.Close() == nil
}

func removeSignal(directory, file string) {
	if info, err := observed.Lstat(directory); err != nil || !checkrun.PrivateDirectory(info) {
		return
	}
	_ = os.Remove(file)
	// The last listener leaves no folder behind. While other listeners are registered it is not empty and stays.
	_ = os.Remove(directory)
}

// listenForEditorRefresh calls request each time a check asks. It does nothing when no private folder can be had.
func listenForEditorRefresh(root string, getenv func(string) string, request func()) *refreshListener {
	directory, ok := checkrun.EditorSignalDirectory(root, getenv)
	identifier := make([]byte, 16)
	if _, err := rand.Read(identifier); err != nil || !ok {
		return nil
	}
	file := filepath.Join(directory, "watch-"+hex.EncodeToString(identifier))
	if !registerSignal(directory, file) {
		return nil
	}
	listener := &refreshListener{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(listener.done)
		ticker := time.NewTicker(registrationPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-listener.stop:
				removeSignal(directory, file)
				return
			case <-ticker.C:
			}
			if _, err := observed.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if !registerSignal(directory, file) {
				<-listener.stop
				return
			}
			request()
		}
	}()
	return listener
}
