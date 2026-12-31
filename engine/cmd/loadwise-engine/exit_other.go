//go:build !windows

package main

import (
	"os"
	"syscall"
)

// launcherDescriptor is the fourth stream of a process: Node numbers the streams of a child as its descriptors.
const launcherDescriptor = 3

// launcherStream is nil when the variable was set without a stream: the descriptor is then free, or the runtime's own,
// and a file the scan opens could get its number. Node hands over a socket, other parents a pipe.
func launcherStream() *os.File { return streamAt(launcherDescriptor) }

func streamAt(descriptor int) *os.File {
	var status syscall.Stat_t
	if syscall.Fstat(descriptor, &status) != nil {
		return nil
	}
	if kind := status.Mode & syscall.S_IFMT; kind != syscall.S_IFSOCK && kind != syscall.S_IFIFO {
		return nil
	}
	// Git and the other programs a scan starts must not hold it open.
	syscall.CloseOnExec(descriptor)
	return os.NewFile(uintptr(descriptor), "launcher")
}

// leaveWorkingDirectory has nothing to do: a folder in use can be removed.
func leaveWorkingDirectory() {}
