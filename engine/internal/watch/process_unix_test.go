//go:build !windows

package watch

import (
	"bufio"
	"os/exec"
	"testing"
	"time"
)

// A descendant that ignores the request to stop must be killed, and the tree is stopped only once it is gone.
func TestStoppingATreeKillsADescendantThatStays(t *testing.T) {
	command := exec.Command("sh", "-c", `sh -c 'trap "" TERM; echo ready; while :; do sleep 1; done' & wait`)
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	tree, err := startTree(command)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(output).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(exited)
	}()
	started := time.Now()
	if !tree.stop(command, exited, false) {
		t.Fatal("the tree did not stop")
	}
	if tree.signal(0) {
		t.Error("a process of the tree is still running")
	}
	if time.Since(started) < shutdownLimit {
		t.Error("the descendant was not given time to stop by itself")
	}
}
