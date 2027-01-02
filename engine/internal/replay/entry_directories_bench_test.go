package replay

import (
	"fmt"
	"testing"
)

func BenchmarkDecodeDirectoryManifest(b *testing.B) {
	for _, count := range []int{64, 15_201, 50_000} {
		b.Run(fmt.Sprintf("directories=%d", count), func(b *testing.B) {
			records := make([]directory, count)
			for i := range records {
				records[i] = directory{
					path:   fmt.Sprintf("/project/packages/module-%d/src", i),
					depth:  depthNames,
					names:  []string{"index.ts"},
					absent: []string{"package.json"},
				}
			}
			encoded := (&entry{manifest: manifest{directories: records}}).encode()
			if len(encoded) == 0 {
				b.Fatal("synthetic manifest exceeds the entry limit")
			}
			b.SetBytes(int64(len(encoded)))
			b.ReportAllocs()
			for b.Loop() {
				decoded, err := decodeEntry(encoded)
				if err != nil || len(decoded.manifest.directories) != count {
					b.Fatalf("failed to decode %d directories: %v", count, err)
				}
			}
		})
	}
}
