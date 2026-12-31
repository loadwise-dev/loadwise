package tui

// The real terminal: raw mode, the alternate screen, and putting both back.

import (
	"io"
	"os"
	"sync"
	"time"
)

const (
	enterScreen = "\x1b[?1049h\x1b[?25l"
	leaveScreen = "\x1b[?25h\x1b[?1049l"

	// slowWrite is how long a write may take before the next frames wait for it.
	slowWrite = 20 * time.Millisecond
	// restoreWait bounds the wait for a terminal that stopped reading; its modes are put back either way.
	restoreWait  = 2 * time.Second
	writeBacklog = 16
)

type writeRequest struct {
	text     string
	done     chan struct{}
	mutex    sync.Mutex
	finished bool
	drained  func()
}

type terminal struct {
	in, out *os.File
	writes  chan *writeRequest
	mutex   sync.Mutex
	// restoreModes is nil while the terminal is as it was found.
	restoreModes func()
}

func newTerminal(in, out *os.File) *terminal {
	t := &terminal{in: in, out: out, writes: make(chan *writeRequest, writeBacklog)}
	go func() {
		for request := range t.writes {
			// A write that fails leaves nothing to retry: the terminal is gone and its input ends too.
			_, _ = io.WriteString(t.out, request.text)
			request.mutex.Lock()
			request.finished = true
			drained := request.drained
			request.mutex.Unlock()
			close(request.done)
			if drained != nil {
				drained()
			}
		}
	}()
	return t
}

// enter switches to raw mode and the alternate screen. The first frame follows from the caller.
func (t *terminal) enter() error {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	if t.restoreModes != nil {
		return nil
	}
	restore, err := rawMode(t.in, t.out)
	if err != nil {
		return err
	}
	t.restoreModes = restore
	t.Write(enterScreen, nil)
	return nil
}

func (t *terminal) Write(text string, drained func()) bool {
	request := &writeRequest{text: text, done: make(chan struct{})}
	select {
	case t.writes <- request:
	default:
		return true // The terminal stopped reading long ago; the frame is lost with it.
	}
	select {
	case <-request.done:
		return true
	case <-time.After(slowWrite):
	}
	request.mutex.Lock()
	defer request.mutex.Unlock()
	if request.finished {
		return true
	}
	request.drained = drained
	return false
}

func (t *terminal) Size() (int, int) { return terminalDimensions(t.out) }

func (t *terminal) Restore() {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	if t.restoreModes == nil {
		return
	}
	request := &writeRequest{text: leaveScreen, done: make(chan struct{})}
	deadline := time.After(restoreWait)
	select {
	case t.writes <- request:
		select {
		case <-request.done:
		case <-deadline:
		}
	case <-deadline:
	}
	t.restoreModes()
	t.restoreModes = nil
}
