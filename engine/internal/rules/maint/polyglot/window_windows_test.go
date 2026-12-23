package polyglot

import (
	"os/exec"
	"syscall"
	"testing"
)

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
