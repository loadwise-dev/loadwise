package edithook

import (
	iofs "io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

var userNameProcedure = windows.NewLazySystemDLL("advapi32.dll").NewProc("GetUserNameW")

// userName is os.userInfo().username.
func userName() string {
	buffer := make([]uint16, 257)
	size := uint32(len(buffer))
	if result, _, _ := userNameProcedure.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size))); result == 0 {
		return ""
	}
	return windows.UTF16ToString(buffer)
}

// trustedTemporary requires a temporary folder inside the user's profile: Windows files inherit its access list.
func trustedTemporary(base string, _ iofs.FileInfo) bool {
	profile, err := windows.GetCurrentProcessToken().GetUserProfileDirectory()
	if err != nil {
		return false
	}
	real, err := observed.Realpath(profile)
	if err != nil {
		return false
	}
	within := relative(real, base)
	return within != "" && !outsideRoot(within) && !strings.HasPrefix(within, `\`)
}

func private(iofs.FileInfo) bool { return true }

func hideWindow(command *exec.Cmd) { command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

func isolate(command *exec.Cmd) { hideWindow(command) }

func killGroup(process *os.Process) bool { return process.Kill() == nil }

// checkerJob ends the checkers when the hook is ended, as Node ends its children; what they start may leave the job.
var checkerJob = sync.OnceValue(func() windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
})

func tie(process *os.Process) {
	if job := checkerJob(); job != 0 {
		_ = process.WithHandle(func(handle uintptr) { _ = windows.AssignProcessToJobObject(job, windows.Handle(handle)) })
	}
}
