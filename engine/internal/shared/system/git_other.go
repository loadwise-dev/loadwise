//go:build !windows

package system

import (
	"os/exec"
	"time"
)

// HideWindow keeps a console program from opening a window of its own on Windows.
func HideWindow(*exec.Cmd)            {}
func cleanupGit(*exec.Cmd, time.Time) {}
