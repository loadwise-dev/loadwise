package plan

import "github.com/loadwise-dev/loadwise/engine/internal/machine"

// freeMemoryBytes is the free memory of Node on this platform (process.availableMemory), a cgroup's limit included.
func freeMemoryBytes() uint64 {
	return machine.FreeMemory()
}
