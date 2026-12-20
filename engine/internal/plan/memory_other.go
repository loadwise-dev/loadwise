//go:build !windows

package plan

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// freeMemoryBytes is os.freemem() of Node on Linux: MemAvailable of /proc/meminfo. Elsewhere it is unknown and 0.
func freeMemoryBytes() uint64 {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[0] == "MemAvailable:" {
			kilobytes, err := strconv.ParseUint(fields[1], 10, 64)
			if err == nil {
				return kilobytes * 1024
			}
		}
	}
	return 0
}
