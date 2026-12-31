package tui

// The Windows console, in virtual terminal mode: it reads and writes the same sequences a Unix terminal does.

import (
	"os"
	"os/exec"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

const (
	// resizePoll is how often the window size is read: virtual terminal input reports no resize.
	resizePoll = 100 * time.Millisecond
	// emptyReadPause keeps a read that returned nothing from spinning.
	emptyReadPause = 10 * time.Millisecond
	readUnits      = 1024
	surrogateLow   = 0xD800
	surrogateHigh  = 0xDC00
)

func consoleMode(file *os.File, change func(uint32) uint32) (restore func(), err error) {
	handle := windows.Handle(file.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		return nil, err
	}
	if err := windows.SetConsoleMode(handle, change(mode)); err != nil {
		return nil, err
	}
	return func() { _ = windows.SetConsoleMode(handle, mode) }, nil
}

// outputMode lets file read escape sequences. It does nothing for what is no console.
func outputMode(file *os.File) (restore func()) {
	restore, err := consoleMode(file, func(mode uint32) uint32 {
		return mode | windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	})
	if err != nil {
		return func() {}
	}
	return restore
}

// rawMode gives every key to the program, Ctrl+C included.
func rawMode(in, out *os.File) (func(), error) {
	restoreInput, err := consoleMode(in, func(mode uint32) uint32 {
		mode &^= windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT
		return mode | windows.ENABLE_VIRTUAL_TERMINAL_INPUT
	})
	if err != nil {
		return nil, err
	}
	restoreOutput := outputMode(out)
	return func() {
		restoreOutput()
		restoreInput()
	}, nil
}

// terminalDimensions is the visible window.
func terminalDimensions(file *os.File) (int, int) {
	var info windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(windows.Handle(file.Fd()), &info) != nil {
		return 0, 0
	}
	return max(0, int(info.Window.Right-info.Window.Left+1)), max(0, int(info.Window.Bottom-info.Window.Top+1))
}

// readInput hands over the console's input as UTF-8 until it cannot be read. It reads with ReadConsole because
// os.File takes Ctrl+Z for the end of the input.
func readInput(in *os.File, deliver func([]byte)) {
	handle := windows.Handle(in.Fd())
	buffer := make([]uint16, readUnits)
	var held []uint16
	for {
		var count uint32
		if err := windows.ReadConsole(handle, &buffer[0], readUnits, &count, nil); err != nil {
			return
		}
		if count == 0 {
			time.Sleep(emptyReadPause)
			continue
		}
		units := append(held, buffer[:count]...)
		held = nil
		if last := units[len(units)-1]; last >= surrogateLow && last < surrogateHigh {
			held, units = []uint16{last}, units[:len(units)-1]
		}
		deliver([]byte(string(utf16.Decode(units))))
	}
}

var terminalSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// watchResize calls resized whenever the window may have changed, until stop.
func watchResize(resized func()) (stop func()) {
	ticker := time.NewTicker(resizePoll)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				resized()
			case <-done:
				return
			}
		}
	}()
	return func() {
		ticker.Stop()
		close(done)
	}
}

// handleJobControl has nothing to do: Windows cannot suspend a console program.
func handleJobControl(os.Signal, *terminal) (redraw bool) { return false }

func detach(command *exec.Cmd) {
	const detachedProcess = 0x00000008
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | windows.CREATE_NEW_PROCESS_GROUP}
}
