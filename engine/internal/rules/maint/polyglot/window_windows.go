package polyglot

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The engine keeps the only handle. Windows closes it even on abrupt engine exit.
var parserJob = sync.OnceValue(func() windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
})

func startParser(command *exec.Cmd) error {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.HideWindow = true
	command.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
	job := parserJob()
	if err := command.Start(); err != nil {
		return err
	}
	// A host job may disallow nesting. Context cancellation still covers normal check timeouts.
	if job != 0 {
		_ = command.Process.WithHandle(func(handle uintptr) {
			_ = windows.AssignProcessToJobObject(job, windows.Handle(handle))
		})
	}
	return nil
}

func waitParser(command *exec.Cmd) error { return command.Wait() }
