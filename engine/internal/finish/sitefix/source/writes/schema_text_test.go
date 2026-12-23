package writes

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSchemaTextSkipsUnreadableEntry(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, schemaFolder)
	if err := os.MkdirAll(filepath.Join(folder, "b.prisma"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.prisma", "c.prisma", "d.txt"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := schemaTextOf(root); got != "a.prisma\nc.prisma" {
		t.Fatalf("schema text = %q", got)
	}
}
