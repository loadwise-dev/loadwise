package pgquery

import (
	"math"
	"testing"

	"github.com/tetratelabs/wazero/api"
)

type iovecMemory struct {
	api.Memory
	lengths map[uint32]uint32
}

func (iovecMemory) Size() uint32 { return 16 }

func (memory iovecMemory) ReadUint32Le(offset uint32) (uint32, bool) {
	length, ok := memory.lengths[offset]
	return length, ok
}

func TestIovecTotal(t *testing.T) {
	memory := iovecMemory{lengths: map[uint32]uint32{4: 7, 12: 11}}
	if total, errno := iovecTotal(memory, 0, 2); total != 18 || errno != 0 {
		t.Fatalf("valid iovecs returned %d, errno %d", total, errno)
	}
	if total, errno := iovecTotal(memory, memory.Size(), 0); total != 0 || errno != 0 {
		t.Fatalf("empty iovec array at end of memory returned %d, errno %d", total, errno)
	}
	memory.lengths[12] = math.MaxUint32 - memory.lengths[4]
	if total, errno := iovecTotal(memory, 0, 2); total != math.MaxUint32 || errno != 0 {
		t.Fatalf("largest valid byte count returned %d, errno %d", total, errno)
	}
	for _, start := range []uint32{1, math.MaxUint32} {
		if _, errno := iovecTotal(memory, start, 2); errno != errnoFault {
			t.Errorf("out-of-range iovecs at %d returned errno %d", start, errno)
		}
	}
	delete(memory.lengths, 12)
	if _, errno := iovecTotal(memory, 0, 2); errno != errnoFault {
		t.Errorf("unreadable length returned errno %d", errno)
	}
	memory.lengths[12] = math.MaxUint32
	if _, errno := iovecTotal(memory, 0, 2); errno != errnoOverflow {
		t.Errorf("overflow returned errno %d", errno)
	}
}
