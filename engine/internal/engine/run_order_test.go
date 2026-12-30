package engine

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestLargestFirstPreservesRequestOrderAmongEqualSizes(t *testing.T) {
	jobs := []protocol.Job{{SourceBytes: 5}, {SourceBytes: 9}, {SourceBytes: 5}, {SourceBytes: 9}, {}}
	if order := largestFirst(jobs); !slices.Equal(order, []int{1, 3, 0, 2, 4}) {
		t.Fatalf("job order = %v", order)
	}
}
