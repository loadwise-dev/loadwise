package functioncache

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

// Preserve the original key format so old snapshots and fresh checks agree.
func copyingDeclarationHash(header [10]byte, path, text string) digest {
	hash := sha256.New()
	hash.Write(header[:])
	hash.Write([]byte(path))
	hash.Write([]byte{0})
	hash.Write([]byte(text))
	var result digest
	hash.Sum(result[:0])
	return result
}

func TestDeclarationHashChunkBoundaries(t *testing.T) {
	header := [10]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	chunk := len(declarationHasher{}.buffer)
	for _, path := range []string{"/src/é.ts", strings.Repeat("p", chunk-len(header)), strings.Repeat("x", chunk+1)} {
		boundary := 2*chunk - len(header) - len(path) - 1
		for _, size := range []int{boundary - 1, boundary, boundary + 1, 8 * chunk, minimumBytes} {
			text := strings.Repeat("a", size)
			if hashDeclaration(header, path, text) != copyingDeclarationHash(header, path, text) {
				t.Fatalf("key mismatch for path length %d and declaration length %d", len(path), size)
			}
		}
	}
}

func BenchmarkDeclarationHash(b *testing.B) {
	header := [10]byte{byte(NoCalls)}
	const path = "/project/packages/api/src/handlers/example.ts"
	for _, size := range []int{minimumBytes, 512, 2048, 16384} {
		text := strings.Repeat("x", size)
		want := copyingDeclarationHash(header, path, text)
		for _, variant := range []struct {
			name string
			hash func([10]byte, string, string) digest
		}{
			{"copy", copyingDeclarationHash},
			{"bounded", hashDeclaration},
		} {
			b.Run(fmt.Sprintf("bytes=%d/%s", size, variant.name), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(size))
				for b.Loop() {
					if variant.hash(header, path, text) != want {
						b.Fatal("key mismatch")
					}
				}
			})
		}
	}
}
