//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A user can set the variable without opening a fourth stream. The number then belongs to nothing, or to a file that
// the exit status must not be written into.
func TestTheExitNoticeTakesOnlyAStream(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if streamAt(int(file.Fd())) != nil {
		t.Error("a file was taken for the stream of the launcher")
	}
	const closedDescriptor = 9999
	if streamAt(closedDescriptor) != nil {
		t.Error("a closed descriptor was taken for the stream of the launcher")
	}
	var ends [2]int
	if err := syscall.Pipe(ends[:]); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(ends[0])
	stream := streamAt(ends[1])
	if stream == nil {
		t.Fatal("the pipe of a launcher was refused")
	}
	defer stream.Close()
}
