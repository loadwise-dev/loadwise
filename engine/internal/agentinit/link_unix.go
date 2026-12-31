//go:build !windows

package agentinit

import "syscall"

const noFollowFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
