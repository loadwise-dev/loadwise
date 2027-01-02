package machine

import (
	"io/fs"
	"math"
	"path"
	"strconv"
	"strings"
)

// cgroupFiles names the memory files of one cgroup version.
type cgroupFiles struct {
	limit        string
	usage        string
	inactiveFile string
}

var (
	cgroupV2 = cgroupFiles{limit: "memory.max", usage: "memory.current", inactiveFile: "inactive_file"}
	cgroupV1 = cgroupFiles{limit: "memory.limit_in_bytes", usage: "memory.usage_in_bytes", inactiveFile: "total_inactive_file"}
)

const unlimited = uint64(math.MaxUint64)

// cgroupMemory is the lowest memory limit of the process's control group and its ancestors, and the least headroom
// under any of them; both are unlimited when no group limits memory. membership is /proc/self/cgroup and mount is
// /sys/fs/cgroup. Every ancestor is read because a limit set on a parent (a systemd slice) binds its children, and
// without a cgroup namespace a container's own group is the mount's root, under none of the host paths named.
func cgroupMemory(mount fs.FS, membership string) (limit, headroom uint64) {
	limit, headroom = unlimited, unlimited
	for _, line := range strings.Split(membership, "\n") {
		fields := strings.SplitN(line, ":", 3)
		if len(fields) != 3 {
			continue
		}
		var files cgroupFiles
		var hierarchy string
		switch {
		case fields[0] == "0" && fields[1] == "":
			files, hierarchy = cgroupV2, "."
		case strings.Contains(","+fields[1]+",", ",memory,"):
			files, hierarchy = cgroupV1, "memory"
		default:
			continue
		}
		for group := path.Clean("/" + fields[2]); ; group = path.Dir(group) {
			groupLimit, groupHeadroom := groupMemory(mount, path.Join(hierarchy, group), files)
			limit, headroom = min(limit, groupLimit), min(headroom, groupHeadroom)
			if group == "/" {
				break
			}
		}
	}
	return limit, headroom
}

// groupMemory is one group's limit and headroom. Inactive file pages count as free: the kernel reclaims them before it
// kills, and a scan's own source reads fill them.
func groupMemory(mount fs.FS, directory string, files cgroupFiles) (limit, headroom uint64) {
	limit, ok := readBytes(mount, path.Join(directory, files.limit))
	// In v2 only "max" means unlimited. A numeric zero leaves no headroom.
	if !ok || files == cgroupV1 && limit == 0 {
		return unlimited, unlimited
	}
	usage, ok := readBytes(mount, path.Join(directory, files.usage))
	if !ok {
		return limit, limit
	}
	inactive, _ := statValue(mount, path.Join(directory, "memory.stat"), files.inactiveFile)
	usage -= min(usage, inactive)
	return limit, limit - min(limit, usage)
}

// readBytes reads a file holding one number; "max" (cgroup v2) is not one, and means no limit.
func readBytes(mount fs.FS, file string) (uint64, bool) {
	data, err := fs.ReadFile(mount, file)
	if err != nil {
		return 0, false
	}
	value, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return value, err == nil
}

func statValue(mount fs.FS, file, name string) (uint64, bool) {
	data, err := fs.ReadFile(mount, file)
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if value, found := strings.CutPrefix(line, name+" "); found {
			// meminfo pads the value and appends its unit.
			fields := strings.Fields(value)
			if len(fields) == 0 {
				break
			}
			number, err := strconv.ParseUint(fields[0], 10, 64)
			if err == nil {
				return number, true
			}
			break
		}
	}
	return 0, false
}

func linuxFreeMemory(proc fs.FS, headroom uint64) uint64 {
	const kibibyte = 1024
	available, known := statValue(proc, "meminfo", "MemAvailable:")
	if known {
		headroom = min(headroom, available*kibibyte)
	} else if headroom == unlimited {
		return 0
	}
	// Callers reserve zero for unknown capacity, even when the machine is full.
	return max(1, headroom)
}
