//go:build !windows

package polyglot

import "os/exec"

func hideWindow(*exec.Cmd) {}
