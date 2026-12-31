package watch

// One scan: a child engine whose standard output is read as it comes, with the tree of processes it starts.

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// outputDrainLimit is how long output is still read after the scan's own process has ended.
const outputDrainLimit = 3 * time.Second

const chunkSize = 64 * 1024

type scanResult struct {
	// code is the exit status, -1 when a signal ended the scan.
	code int
	// stopped is whether the whole tree is known to have ended.
	stopped bool
}

type scan struct {
	command *exec.Cmd
	tree    *processTree
	output  chan []byte
	done    chan scanResult
	exited  chan struct{}

	stopOnce    sync.Once
	stopStarted chan struct{}
	stopResult  chan struct{}
	stopOK      bool
}

func startScan(command *exec.Cmd, input []byte) (*scan, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	command.Stdout = writer
	if input != nil {
		command.Stdin = bytes.NewReader(input)
	}
	tree, err := startTree(command)
	_ = writer.Close()
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	running := &scan{command: command, tree: tree, output: make(chan []byte), done: make(chan scanResult, 1),
		exited: make(chan struct{}), stopStarted: make(chan struct{}), stopResult: make(chan struct{})}
	drained := make(chan struct{})
	go running.read(reader, drained)
	go running.await(reader, drained)
	return running, nil
}

// read hands over the output. The receiver must take every chunk until done.
func (s *scan) read(reader io.ReadCloser, drained chan<- struct{}) {
	defer close(drained)
	buffer := make([]byte, chunkSize)
	for {
		count, err := reader.Read(buffer)
		if count > 0 {
			s.output <- bytes.Clone(buffer[:count])
		}
		if err != nil {
			return
		}
	}
}

func (s *scan) await(reader io.ReadCloser, drained <-chan struct{}) {
	_ = s.command.Wait()
	close(s.exited)
	code := s.command.ProcessState.ExitCode()
	select {
	case <-drained:
	case <-time.After(outputDrainLimit):
	}
	// A stop asked for from here on finds nothing left to do.
	s.stopOnce.Do(func() {})
	var stopped bool
	select {
	case <-s.stopStarted:
		<-s.stopResult
		stopped = s.stopOK
	default:
		stopped = s.tree.verify(code >= 0 && code <= 2)
	}
	_ = reader.Close()
	<-drained
	s.tree.release()
	s.done <- scanResult{code: code, stopped: stopped}
}

// stop ends the scan in the background; failed is called when its tree cannot be confirmed to have stopped.
func (s *scan) stop(immediate bool, failed func()) {
	s.stopOnce.Do(func() {
		select {
		case <-s.exited:
			// The scan is over; await checks what it left.
			return
		default:
		}
		close(s.stopStarted)
		go func() {
			s.stopOK = s.tree.stop(s.command, s.exited, immediate)
			close(s.stopResult)
			if !s.stopOK {
				_ = s.command.Process.Kill()
				failed()
			}
		}()
	})
}
