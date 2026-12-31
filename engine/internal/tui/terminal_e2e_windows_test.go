package tui

import (
	"io"
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type pseudoTerminal struct {
	shown   output
	input   *os.File
	process windows.Handle
}

func startOnTerminal(t *testing.T, argument string) *pseudoTerminal {
	t.Helper()
	inputRead, inputWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outputRead, outputWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var console windows.Handle
	size := windows.Coord{X: 100, Y: 30}
	if err := windows.CreatePseudoConsole(size, windows.Handle(inputRead.Fd()), windows.Handle(outputWrite.Fd()), 0,
		&console); err != nil {
		t.Skip("no pseudo console:", err)
	}
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		t.Fatal(err)
	}
	defer attributes.Delete()
	// The attribute's value is the handle itself, not its address.
	if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		*(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{executable, argument}))
	if err != nil {
		t.Fatal(err)
	}
	startup := &windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(*startup))
	// Without this the child takes the test's redirected handles instead of the console.
	startup.Flags = windows.STARTF_USESTDHANDLES
	var process windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil,
		&startup.StartupInfo, &process); err != nil {
		t.Fatal(err)
	}
	terminal := &pseudoTerminal{input: inputWrite, process: process.Process}
	go func() { _, _ = io.Copy(&terminal.shown, outputRead) }()
	t.Cleanup(func() {
		_ = windows.TerminateProcess(process.Process, 1)
		windows.ClosePseudoConsole(console)
		_ = windows.CloseHandle(process.Thread)
		_ = windows.CloseHandle(process.Process)
		for _, file := range []*os.File{inputRead, inputWrite, outputRead, outputWrite} {
			_ = file.Close()
		}
	})
	return terminal
}

func (p *pseudoTerminal) send(t *testing.T, typed string) {
	t.Helper()
	time.Sleep(200 * time.Millisecond)
	if _, err := p.input.WriteString(typed); err != nil {
		t.Fatal(err)
	}
}

func (p *pseudoTerminal) wait(t *testing.T) int {
	t.Helper()
	if event, err := windows.WaitForSingleObject(p.process, 30_000); err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("still running: %q", p.shown.String())
	}
	var code uint32
	if err := windows.GetExitCodeProcess(p.process, &code); err != nil {
		t.Fatal(err)
	}
	return int(code)
}

// restored has nothing to read: the console and its modes end with the process.
func (p *pseudoTerminal) restored(*testing.T) {}
