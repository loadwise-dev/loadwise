package pgquery

import (
	"os"
	"path/filepath"
	"testing"
)

// cacheBase points the user's cache folder at a fresh one and returns where the compiled code is then kept.
func cacheBase(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	// What os.UserCacheDir reads on Windows, on macOS and elsewhere.
	t.Setenv("LocalAppData", base)
	t.Setenv("HOME", base)
	t.Setenv("XDG_CACHE_HOME", base)
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(cache, "loadwise", "pgquery-wazero")
}

func sameFolder(t *testing.T, left string, right string) bool {
	t.Helper()
	first, err := os.Stat(left)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(right)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(first, second)
}

func TestCompiledCodeIsKeptInTheUsersCacheFolder(t *testing.T) {
	directory := cacheBase(t)
	folder := cacheFolder()
	if folder == nil {
		t.Skip("no compiler for this processor")
	}
	defer folder.Close()
	if !sameFolder(t, folder.Path, directory) {
		t.Fatalf("the folder is %s, want %s", folder.Path, directory)
	}
	if _, cache := runtimeConfig(folder); cache == nil {
		t.Fatal("the folder is not used for compiled code")
	}
	if listed, err := os.ReadDir(directory); err != nil || len(listed) != 1 {
		t.Errorf("the compiler's cache made %v in the folder (%v)", listed, err)
	}
}

// Compiled code is run as found: a folder that another account can write in must not be where it is looked for.
func TestCompiledCodeIsNotKeptWhereAnotherAccountCanWrite(t *testing.T) {
	directory := cacheBase(t)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	openToOthers(t, directory)
	folder := cacheFolder()
	defer folder.Close()
	if folder != nil && sameFolder(t, folder.Path, directory) {
		t.Fatal("the folder another account can write in is used")
	}
	_, cache := runtimeConfig(folder)
	if (cache != nil) != (folder != nil) {
		t.Errorf("a private folder (%v) and a cache of compiled code (%v) go together", folder != nil, cache != nil)
	}
	if listed, err := os.ReadDir(directory); err != nil || len(listed) != 0 {
		t.Errorf("the folder another account can write in now holds %v (%v)", listed, err)
	}
}
