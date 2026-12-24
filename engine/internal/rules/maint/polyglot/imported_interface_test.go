package polyglot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGoMethodOfAnImportedInterface(t *testing.T) {
	const header = "package web\n\nimport (\n\t\"io\"\n\t\"example.com/oidc/pkg/op/v3\"\n\t\"example.com/app/store\"\n)\n\n"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &scan{request: Request{Root: root}}
	for before, want := range map[string]bool{
		header + "// Implements the op.DeviceStorage interface.\nfunc (s *Store) Save":                   true,
		header + "// Save implements [op.DeviceStorage].\nfunc (s *Store) Save":                          true,
		header + "// Save does not yet implement op.DeviceStorage.\nfunc (s *Store) Save":                false,
		header + "// The writer argument implements io.Writer.\nfunc (s *Store) Save":                    false,
		header + "// Save takes a store that implements the op.Storage interface.\nfunc (s *Store) Save": false,
		header + "// Implements the store.Keeper interface.\nfunc (s *Store) Save":                       false,
		header + "// Implements the local.Storage interface.\nfunc (s *Store) Save":                      false,
		header + "// Implements the op.DeviceStorage interface.\nfunc Save":                              false,
		header + "// Implements the op.DeviceStorage interface.\n\nfunc (s *Store) Save":                 false,
	} {
		if got := s.implementsImportedInterface("web/store.go", before); got != want {
			t.Errorf("%q: got %v, want %v", before, got, want)
		}
	}
}
