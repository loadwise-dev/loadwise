package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRealpathOfListedChildMatchesEvalSymlinks(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "apps", "Web")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(nested, "package.json")
	if err := os.WriteFile(manifest, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := newFiles(nil)
	if _, err := cache.realpath(root); err != nil {
		t.Fatal(err)
	}
	for _, filename := range []string{filepath.Join(root, "apps"), nested, manifest} {
		cache.readDirectory(filepath.Dir(filename))
		if _, listed := cache.realListedChild(filename); !listed {
			t.Fatalf("%s should resolve from its parent's listing", filename)
		}
		got, err := cache.realpath(filename)
		if err != nil {
			t.Fatal(err)
		}
		want, err := filepath.EvalSymlinks(filename)
		if err != nil {
			t.Fatal(err)
		}
		if want, _ = filepath.Abs(want); got != want {
			t.Fatalf("realpath(%s) = %s, want %s", filename, got, want)
		}
	}
}

func TestRealpathOfListedLinkFollowsTheLink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
	cache := newFiles(nil)
	if _, err := cache.realpath(root); err != nil {
		t.Fatal(err)
	}
	cache.readDirectory(root)
	if _, listed := cache.realListedChild(link); listed {
		t.Fatal("a link must not resolve from its parent's listing")
	}
	got, err := cache.realpath(link)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := cache.realpath(target); got != want {
		t.Fatalf("realpath(link) = %s, want %s", got, want)
	}
}
