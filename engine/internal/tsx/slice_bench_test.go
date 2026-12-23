package tsx

import (
	"strings"
	"testing"
)

func BenchmarkSliceNearEnd(b *testing.B) {
	text := strings.Repeat("a", 4096)
	for b.Loop() {
		Slice(text, 4048, 4080)
	}
}
