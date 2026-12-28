//go:build !windows

package files

import "os/exec"

func hideWindow(*exec.Cmd) {}
