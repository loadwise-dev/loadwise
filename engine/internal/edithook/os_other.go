//go:build !windows

package edithook

import (
	iofs "io/fs"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// userName is the owner part of the temporary folder names: Node uses the user id where there is one.
func userName() string {
	if current, err := user.Current(); err == nil && current.Uid != "" {
		return current.Uid
	}
	return strconv.Itoa(os.Getuid())
}

func ownerOf(info iofs.FileInfo) (int, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(stat.Uid), true
}

// trustedTemporary requires a temporary folder of this user or root that others cannot rewrite.
func trustedTemporary(_ string, info iofs.FileInfo) bool {
	owner, ok := ownerOf(info)
	if !ok || owner != os.Getuid() && owner != 0 {
		return false
	}
	return info.Mode().Perm()&0o022 == 0 || info.Mode()&iofs.ModeSticky != 0
}

func private(info iofs.FileInfo) bool {
	owner, ok := ownerOf(info)
	return ok && owner == os.Getuid() && info.Mode().Perm()&0o077 == 0
}

func hideWindow(*exec.Cmd) {}

// isolate puts the checker in a group of its own, so that its native scanners end with it.
func isolate(command *exec.Cmd) { command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killGroup(process *os.Process) bool {
	if syscall.Kill(-process.Pid, syscall.SIGKILL) == nil {
		return true
	}
	_ = process.Kill()
	return false
}

func tie(*os.Process) {}
