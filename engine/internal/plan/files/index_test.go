package files

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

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
