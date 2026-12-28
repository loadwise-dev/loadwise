//go:build !windows && !linux && !darwin

package machine

// TotalMemory is unknown on this platform, so a scan keeps Go's default memory limit.
func TotalMemory() uint64 {
	return 0
}

// FreeMemory is unknown on this platform.
func FreeMemory() uint64 {
	return 0
}
