//go:build !windows

package system

import (
	"os/exec"
	"time"
)

func hideGitWindow(*exec.Cmd)         {}
func cleanupGit(*exec.Cmd, time.Time) {}
