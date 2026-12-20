//go:build !windows && !linux && !darwin

package main

// totalMemory is unknown on this platform, so the scan keeps Go's default memory limit.
func totalMemory() uint64 {
	return 0
}
