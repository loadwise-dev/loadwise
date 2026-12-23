package shapes

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDrizzleOutputPath(t *testing.T) {
	root := t.TempDir()
	if resolveFrom(root, "nested") != filepath.Join(root, "nested") || resolveFrom(root, root) != root {
		t.Fatal("relative or absolute output changed")
	}
	if err := os.WriteFile(filepath.Join(root, "drizzle.config.ts"), []byte(`export default {dialect: "mysql", out: ""}`), 0600); err != nil {
		t.Fatal(err)
	}
	if drizzleKitMigrations(root) {
		t.Fatal("empty out must keep the default output directory")
	}
	if err := os.Mkdir(filepath.Join(root, "drizzle"), 0700); err != nil {
		t.Fatal(err)
	}
	if !drizzleKitMigrations(root) {
		t.Fatal("default directory not detected")
	}
	if got := resolveFrom(root, ""); got != root {
		t.Fatalf("empty path resolved to %q, want %q", got, root)
	}
}
