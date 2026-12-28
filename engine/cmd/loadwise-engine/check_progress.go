package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
)

func showCheckProgress(options checkrun.Options) bool {
	if !options.StdoutTTY || !options.StderrTTY {
		return false
	}
	for _, arg := range options.Argv {
		name, _, _ := strings.Cut(arg, "=")
		switch name {
		case "--":
			return true
		case "--json", "--format", "--review", "--confidence", "--runs":
			return false
		}
	}
	return true
}

// Combined checks have no reliable file total while discovery is still running.
// Show elapsed time on a terminal and join the writer before printing results.
func startCheckProgress(options checkrun.Options, stderr io.Writer, interval time.Duration) func() {
	if !showCheckProgress(options) {
		return func() {}
	}
	stop, done := make(chan struct{}), make(chan struct{})
	started := time.Now()
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		width := 0
		for {
			select {
			case <-stop:
				if width > 0 {
					fmt.Fprintf(stderr, "\r%*s\r", width, "")
				}
				return
			case now := <-ticker.C:
				line := fmt.Sprintf("Scanning... %s elapsed", now.Sub(started).Round(time.Second))
				fmt.Fprintf(stderr, "\r%-*s", width, line)
				width = max(width, len(line))
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}
