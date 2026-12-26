package machine

import (
	"os"
	"strings"
	"syscall"
)

const kibibyte = 1024

// TotalMemory is the physical memory in bytes, or the cgroup's limit when that is lower; 0 when unknown.
func TotalMemory() uint64 {
	info := syscall.Sysinfo_t{}
	if syscall.Sysinfo(&info) != nil {
		return 0
	}
	limit, _ := processCgroupMemory()
	return min(uint64(info.Totalram)*uint64(info.Unit), limit)
}

// FreeMemory is MemAvailable of /proc/meminfo, or the headroom under the cgroup's limit when that is lower; 0 when
// unknown.
func FreeMemory() uint64 {
	_, headroom := processCgroupMemory()
	available := availableMemory()
	if available == 0 {
		return 0
	}
	// A full group still answers 1 byte: 0 would read as unknown.
	return max(1, min(available, headroom))
}

func availableMemory() uint64 {
	// meminfo names the value "MemAvailable:   123 kB".
	return statValue(os.DirFS("/proc"), "meminfo", "MemAvailable:") * kibibyte
}

func processCgroupMemory() (limit, headroom uint64) {
	membership, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return unlimited, unlimited
	}
	return cgroupMemory(os.DirFS("/sys/fs/cgroup"), strings.TrimSpace(string(membership)))
}
