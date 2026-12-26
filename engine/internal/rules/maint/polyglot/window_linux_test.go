package polyglot

import (
	"os/exec"
	"syscall"
	"testing"
)

func TestParserParentLifetime(t *testing.T) {
	command := &exec.Cmd{SysProcAttr: &syscall.SysProcAttr{Setpgid: true}}
	if err := startParser(command); err == nil {
		t.Fatal("empty command started")
	}
	if !command.SysProcAttr.Setpgid || command.SysProcAttr.Pdeathsig != syscall.SIGKILL {
		t.Fatalf("unexpected parser startup attributes: %+v", command.SysProcAttr)
	}
}
