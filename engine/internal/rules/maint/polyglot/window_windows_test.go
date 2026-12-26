package polyglot

import (
	"os/exec"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestParserJobLifetime(t *testing.T) {
	job := parserJob()
	if job == 0 {
		t.Fatal("no job to contain parsers")
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		t.Fatal(err)
	}
	if info.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE == 0 {
		t.Fatal("parser job would outlive the engine")
	}
}

func TestAstGrepStartsWithoutConsole(t *testing.T) {
	// An empty command fails before starting a process.
	command := &exec.Cmd{SysProcAttr: &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}}
	if err := (&scan{}).start(command); err == nil {
		t.Fatal("an empty command unexpectedly started")
	}
	const createNoWindow = 0x08000000
	if !command.SysProcAttr.HideWindow || command.SysProcAttr.CreationFlags != createNoWindow|syscall.CREATE_NEW_PROCESS_GROUP {
		t.Fatalf("unexpected ast-grep startup attributes: %+v", command.SysProcAttr)
	}
}
