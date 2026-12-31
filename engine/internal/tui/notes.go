package tui

// What this process prints while the screens are up: the in-process fix runs warn, and so does code under them. None
// of it may reach the terminal raw, so it is kept, shown in the status line and printed again after leaving.

import (
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// drainWait bounds the wait for a program that was started meanwhile and still holds the captured output.
const drainWait = time.Second

// noteLog collects printed lines, each once. Its methods do nothing on nil.
type noteLog struct {
	mutex sync.Mutex
	lines []string
	seen  map[string]bool
	shown int
}

func (log *noteLog) add(printed string) {
	if log == nil {
		return
	}
	log.mutex.Lock()
	defer log.mutex.Unlock()
	for line := range strings.SplitSeq(printed, "\n") {
		line = jskit.Trim(line)
		if line == "" || log.seen[line] {
			continue
		}
		if log.seen == nil {
			log.seen = map[string]bool{}
		}
		log.seen[line] = true
		log.lines = append(log.lines, line)
	}
}

func (log *noteLog) Write(printed []byte) (int, error) {
	log.add(string(printed))
	return len(printed), nil
}

// fresh is the first line not yet put on screen, "" without one.
func (log *noteLog) fresh() string {
	if log == nil {
		return ""
	}
	log.mutex.Lock()
	defer log.mutex.Unlock()
	if log.shown == len(log.lines) {
		return ""
	}
	line := log.lines[log.shown]
	log.shown = len(log.lines)
	return text.TerminalSafe(line)
}

// all is every line, for the terminal once the screens are gone.
func (log *noteLog) all() string {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	if len(log.lines) == 0 {
		return ""
	}
	return text.TerminalSafe(strings.Join(log.lines, "\n")) + "\n"
}

// captureOutput sends this process's standard output and error to log until restore. The screens write to the files
// they were given, so they are not affected.
func captureOutput(log *noteLog) (restore func(), err error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = writer, writer
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		_, _ = io.Copy(log, reader)
		_ = reader.Close()
	}()
	return sync.OnceFunc(func() {
		os.Stdout, os.Stderr = stdout, stderr
		_ = writer.Close()
		select {
		case <-drained:
		case <-time.After(drainWait):
		}
	}), nil
}
