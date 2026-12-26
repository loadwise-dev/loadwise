//go:build !windows && !linux

package polyglot

import "os/exec"

func startParser(command *exec.Cmd) error { return command.Start() }

func waitParser(command *exec.Cmd) error { return command.Wait() }
