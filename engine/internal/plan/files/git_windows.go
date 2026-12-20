package files

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func hideWindow(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

func executableFile(string) bool { return true }
