package replay

import (
	"bytes"
	"crypto/sha256"
	"testing"
)

func TestDecodeDirectoryCount(t *testing.T) {
	for _, count := range []int{0, 1, maxInitialDirectories, maxInitialDirectories + 1} {
		// Minimum-sized records leave no slack for a stricter byte-count check.
		original := &entry{manifest: manifest{directories: make([]directory, count)}}
		encoded := original.encode()
		decoded, err := decodeEntry(encoded)
		if err != nil {
			t.Fatalf("%d directories: %v", count, err)
		}
		records := decoded.manifest.directories
		if len(records) != count || (records == nil) != (count == 0) {
			t.Fatalf("%d directories: got length %d, nil %v", count, len(records), records == nil)
		}
		if count != 0 && (records[count-1].names == nil || records[count-1].absent == nil) {
			t.Fatal("empty name lists should remain non-nil")
		}
		if !bytes.Equal(encoded, decoded.encode()) {
			t.Fatalf("%d directories did not round-trip", count)
		}
	}
}

func TestDecodeTruncatedDirectoryWithValidChecksum(t *testing.T) {
	encoded := (&entry{manifest: manifest{directories: []directory{{}}}}).encode()
	truncated := encoded[:len(encoded)-1]
	sum := sha256.Sum256(truncated[entryHeaderSize:])
	copy(truncated[len(entryMagic):entryHeaderSize], sum[:])
	if decoded, err := decodeEntry(truncated); decoded != nil || err != errCorrupt {
		t.Fatalf("truncated directory: got %v, %v", decoded, err)
	}
}
