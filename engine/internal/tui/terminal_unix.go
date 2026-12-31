//go:build !windows

package tui

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

const readBytes = 4096

// outputMode has nothing to change: a Unix terminal reads escape sequences.
func outputMode(*os.File) (restore func()) { return func() {} }

// rawMode is libuv's: every key reaches the program, and output still turns "\n" into a new line.
func rawMode(in, _ *os.File) (func(), error) {
	descriptor := int(in.Fd())
	found, err := unix.IoctlGetTermios(descriptor, getTermios)
	if err != nil {
		return nil, err
	}
	raw := *found
	raw.Iflag &^= unix.BRKINT | unix.ICRNL | unix.INPCK | unix.ISTRIP | unix.IXON
	raw.Oflag |= unix.ONLCR
	raw.Cflag |= unix.CS8
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.IEXTEN | unix.ISIG
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(descriptor, setTermios, &raw); err != nil {
		return nil, err
	}
	// A terminal that is gone has no modes left to put back.
	return func() { _ = unix.IoctlSetTermios(descriptor, setTermios, found) }, nil
}

func terminalDimensions(file *os.File) (int, int) {
	size, err := unix.IoctlGetWinsize(int(file.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return 0, 0
	}
	return int(size.Col), int(size.Row)
}

// readInput hands over the terminal's input until it ends.
func readInput(in *os.File, deliver func([]byte)) {
	buffer := make([]byte, readBytes)
	for {
		count, err := in.Read(buffer)
		if count > 0 {
			deliver(append([]byte(nil), buffer[:count]...))
		}
		if err != nil {
			return
		}
	}
}

var terminalSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGWINCH, syscall.SIGTSTP,
	syscall.SIGCONT}

// watchResize has nothing to start: SIGWINCH reports a resize.
func watchResize(func()) (stop func()) { return func() {} }

// handleJobControl gives the terminal back before the process stops and takes it again when it continues. It
// reports whether the screen has to be drawn anew.
func handleJobControl(received os.Signal, t *terminal) (redraw bool) {
	switch received {
	case syscall.SIGTSTP:
		t.Restore()
		// Execution goes on from here once something continues the process.
		_ = syscall.Kill(os.Getpid(), syscall.SIGSTOP)
	case syscall.SIGCONT:
		// A process stopped by SIGSTOP kept the screen, while the shell put its own modes back.
		t.Restore()
	default:
		return false
	}
	return t.enter() == nil
}

func detach(command *exec.Cmd) { command.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
