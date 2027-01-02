package functioncache

import (
	"crypto/sha256"
	"encoding/binary"
	"testing"
)

// The same inputs and prior hits exercise both implementations, even when
// the old implementation cannot persist an oversized result.
func BenchmarkFactBudget(b *testing.B) {
	for _, size := range []struct {
		name  string
		count int
	}{
		{"small", maxFacts / 8},
		{"large", 4 * maxFacts},
	} {
		keys := make([]digest, size.count)
		prior := New(nil)
		for i := range keys {
			var input [8]byte
			binary.LittleEndian.PutUint64(input[:], uint64(i))
			keys[i] = sha256.Sum256(input[:])
			if i%4 == 0 {
				prior.include(keys[i], false)
			}
		}
		encoded := prior.Encode()
		b.Run(size.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				index := New(encoded)
				for _, key := range keys {
					_, hit := index.previous[key]
					index.include(key, hit)
				}
				index.Stats()
				index.Encode()
			}
		})
	}
}
