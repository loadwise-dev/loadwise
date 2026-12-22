//go:build !windows

package main

import "syscall"

// currentDirectory is the physical folder the command runs in, as Node's process.cwd() reports it. os.Getwd prefers
// $PWD, which keeps a symlinked spelling that Git's and realpath's answers do not match.
func currentDirectory() (string, error) {
	return syscall.Getwd()
}
