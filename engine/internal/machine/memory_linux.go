package machine

import (
	"os"
	"strings"
	"syscall"
)

// TotalMemory is the physical memory in bytes, or the cgroup's limit when that is lower; 0 when unknown.
func TotalMemory() uint64 {
	info := syscall.Sysinfo_t{}
	if syscall.Sysinfo(&info) != nil {
		return 0
	}
	limit, _ := processCgroupMemory()
	// As in FreeMemory, keep zero reserved for unknown capacity.
	return min(uint64(info.Totalram)*uint64(info.Unit), max(1, limit))
}

// FreeMemory is MemAvailable of /proc/meminfo, or the headroom under the cgroup's limit when that is lower; 0 when
// unknown.
func FreeMemory() uint64 {
	_, headroom := processCgroupMemory()
	return linuxFreeMemory(os.DirFS("/proc"), headroom)
}

func processCgroupMemory() (limit, headroom uint64) {
	membership, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return unlimited, unlimited
	}
	return cgroupMemory(os.DirFS("/sys/fs/cgroup"), strings.TrimSpace(string(membership)))
}
