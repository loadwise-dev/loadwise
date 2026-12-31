package files

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestParseIndexBoundsExtensionLengthBeforeConversion(t *testing.T) {
	const hashSize = 20
	path := filepath.Join(t.TempDir(), "index")
	index := make([]byte, 12+8+1+hashSize)
	copy(index, "DIRC")
	binary.BigEndian.PutUint32(index[4:], 2)
	copy(index[12:], "TEST")
	for _, length := range []uint32{1, 2, 1 << 31, 0xffffffff} {
		binary.BigEndian.PutUint32(index[16:], length)
		if err := os.WriteFile(path, index, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := parseIndex(path, hashSize); ok != (length == 1) {
			t.Errorf("extension length %d accepted = %v", length, ok)
		}
	}
}

func TestParseIndexAdvancesPastEmptyExtension(t *testing.T) {
	const hashSize = 32
	const header = "DIRC\x00\x00\x00\x02\x00\x00\x00\x00"
	const empty = "TEST\x00\x00\x00\x00"
	const payload = "NEXT\x00\x00\x00\x02ok"
	path := filepath.Join(t.TempDir(), "index")
	for _, size := range []int{len(payload), len(payload) - 1} {
		index := append([]byte(header+empty+payload[:size]), make([]byte, hashSize)...)
		if err := os.WriteFile(path, index, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := parseIndex(path, hashSize); ok != (size == len(payload)) {
			t.Errorf("second extension size %d accepted = %v", size, ok)
		}
	}
}

func TestParseIndexRejectsCorruptEntryCount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index")
	header := make([]byte, 12+20)
	copy(header[0:4], "DIRC")
	binary.BigEndian.PutUint32(header[4:8], 2)
	binary.BigEndian.PutUint32(header[8:12], 0xffffffff)
	if err := os.WriteFile(path, header, 0o600); err != nil {
		t.Fatal(err)
	}
	if entries, ok := parseIndex(path, 20); ok || entries != nil {
		t.Fatalf("parseIndex() = (%v, %v), want (nil, false)", entries, ok)
	}
}
