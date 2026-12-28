package polyglot

import (
	"os/exec"
	"runtime"
	"syscall"
)

func startParser(command *exec.Cmd) error {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Pdeathsig = syscall.SIGKILL
	// Linux sends the signal on death of the creating thread, so keep it alive until Wait.
	runtime.LockOSThread()
	if err := command.Start(); err != nil {
		runtime.UnlockOSThread()
		return err
	}
	return nil
}

func waitParser(command *exec.Cmd) error {
	defer runtime.UnlockOSThread()
	return command.Wait()
}
