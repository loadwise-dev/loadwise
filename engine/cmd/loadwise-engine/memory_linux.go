package main

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// totalMemory is the physical memory in bytes, or the cgroup's memory limit when that is lower; 0 when unknown.
func totalMemory() uint64 {
	info := syscall.Sysinfo_t{}
	if syscall.Sysinfo(&info) != nil {
		return 0
	}
	total := uint64(info.Totalram) * uint64(info.Unit)
	for _, file := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		// "max" (cgroup v2) and a huge number (v1) mean no limit.
		if limit, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err == nil && limit > 0 {
			total = min(total, limit)
		}
	}
	return total
}
