package watch

import "os/exec"

// Child is one engine process with the tree of processes it starts, for another command that runs scans
// (internal/tui). The terminal's Ctrl+C does not reach it: whoever started it ends it.
type Child struct{ running *scan }

// StartChild starts command, whose standard output Wait collects.
func StartChild(command *exec.Cmd) (*Child, error) {
	running, err := startScan(command, nil)
	if err != nil {
		return nil, err
	}
	return &Child{running: running}, nil
}

// Wait returns the exit status, -1 when a signal ended the process, and its output. Call it once.
func (child *Child) Wait() (int, []byte) {
	var output []byte
	for {
		select {
		case chunk := <-child.running.output:
			output = append(output, chunk...)
		case result := <-child.running.done:
			return result.code, output
		}
	}
}

// Stop ends the whole tree without waiting.
func (child *Child) Stop() { child.running.stop(false, func() {}) }
