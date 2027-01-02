//go:build windows || linux || darwin

package replay

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestStampWireBytes(t *testing.T) {
	value := stamp{
		kind: kindFile, mode: 0x05040302,
		owner:    0x0d0c0b0a09080706,
		size:     0x1514131211100f0e,
		modified: 0x1d1c1b1a19181716,
		changed:  -2,
		born:     0x2d2c2b2a29282726,
		id:       0x3534333231302f2e,
		device:   0xfd3c3b3a39383736,
	}
	want := [61]byte{
		1, 2, 3, 4, 5,
		6, 7, 8, 9, 10, 11, 12, 13,
		14, 15, 16, 17, 18, 19, 20, 21,
		22, 23, 24, 25, 26, 27, 28, 29,
		254, 255, 255, 255, 255, 255, 255, 255,
		38, 39, 40, 41, 42, 43, 44, 45,
		46, 47, 48, 49, 50, 51, 52, 53,
		54, 55, 56, 57, 58, 59, 60, 253,
	}
	var got [61]byte
	value.encodeInto(&got)
	if got != want {
		t.Fatalf("encoded stamp %x, want %x", got, want)
	}
	digest := sha256.Sum256(want[:])
	writer := directoryWriter{digest: sha256.New()}
	writer.writeStamp(&value)
	if [32]byte(writer.digest.Sum(nil)) != digest || stampDigest(&value) != digest {
		t.Fatal("directory and standalone stamp hashes must match the wire bytes")
	}
}

func TestDirectoryWritersAlternateSharedListings(t *testing.T) {
	source := newDisk()
	records := []directory{
		{path: t.TempDir(), depth: depthNames, names: []string{"item.ts"}},
		{path: t.TempDir(), depth: depthSwept},
		{path: t.TempDir(), depth: depthListed},
	}
	// Prime file stamps before sharing the listings. Unix fills an entire
	// node lazily when it is first stamped.
	for i := range records {
		record := &records[i]
		if err := os.WriteFile(filepath.Join(record.path, "item.ts"), []byte("sample"), 0o600); err != nil {
			t.Fatal(err)
		}
		digest, err := source.digestOf(record, nil)
		if err != nil {
			t.Fatal(err)
		}
		record.digest = digest
	}
	missing := records[0]
	missing.names = []string{"item.ts", "gone.ts"}
	var workers sync.WaitGroup
	for start := range records {
		workers.Go(func() {
			writer := directoryWriter{digest: sha256.New()}
			for step := range len(records) * 2 {
				if step == len(records) {
					if got, err := writer.digestOf(source, &missing, nil); err != errChanged || got != ([32]byte{}) {
						t.Errorf("missing entry returned %x, %v", got, err)
					}
				}
				record := &records[(start+step)%len(records)]
				if got, err := writer.digestOf(source, record, nil); err != nil || got != record.digest {
					t.Errorf("worker %d step %d: got %x, %v, want %x", start, step, got, err, record.digest)
				}
			}
		})
	}
	workers.Wait()
}
