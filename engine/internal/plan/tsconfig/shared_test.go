package tsconfig

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func writeConfigs(t *testing.T, contents map[string]string) (string, *SharedParses) {
	t.Helper()
	root := t.TempDir()
	for name, text := range contents {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, NewSharedParses(root, files.NewDirectories(), nil)
}

func TestEveryHostGetsTheOneParseOfAConfig(t *testing.T) {
	root, shared := writeConfigs(t, map[string]string{"tsconfig.json": "{}", "one.ts": "", "two.vue": ""})
	config := filepath.Join(root, "tsconfig.json")
	shared.Start([]string{config})
	parses := make([]*Parsed, 8)
	var group sync.WaitGroup
	for index := range parses {
		group.Go(func() { parses[index], _ = Parse(config, shared.Host()) })
	}
	group.Wait()
	want, err := Parse(config, OSHost(root))
	if err != nil {
		t.Fatal(err)
	}
	for _, parsed := range parses {
		if parsed != parses[0] || !slices.Equal(parsed.FileNames, want.FileNames) || len(parsed.FileNames) != 2 {
			t.Fatalf("shared parse has %v, want %v", parsed.FileNames, want.FileNames)
		}
	}
	missing := filepath.Join(root, "missing.json")
	_, wantError := Parse(missing, OSHost(root))
	for range 2 {
		if _, err := Parse(missing, shared.Host()); err == nil || err.Error() != wantError.Error() {
			t.Errorf("missing config: %v, want %v", err, wantError)
		}
	}
}

func TestAHostReportsTheUnreadableFoldersOfItsOwnConfigs(t *testing.T) {
	root, shared := writeConfigs(t, map[string]string{"one.json": `{"include":["one/*"]}`, "two.json": `{"include":["two/*"]}`})
	for _, name := range []string{"one", "two"} {
		folder := filepath.ToSlash(filepath.Join(root, name))
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		close(done)
		shared.host.listings[folder] = &listingResult{done: done, err: fs.ErrPermission}
	}
	one, two := filepath.Join(root, "one.json"), filepath.Join(root, "two.json")
	Parse(two, shared.Host())
	for range 2 {
		host := shared.Host()
		Parse(one, host)
		failures := host.(*sharedHost).SourceDirectoryFailures()
		if len(failures) != 1 || failures[filepath.ToSlash(filepath.Join(root, "one"))] == nil {
			t.Errorf("unreadable folders of one.json: %v", failures)
		}
	}
}

// brokenFS has no methods to call, so every read panics.
type brokenFS struct{ vfs.FS }

func TestAPanicOfAnEarlyParseReachesEveryCaller(t *testing.T) {
	shared := NewSharedParses("/", nil, brokenFS{})
	shared.Start([]string{"/one.json", "/two.json"})
	for range 2 {
		for _, config := range []string{"/one.json", "/two.json"} {
			func() {
				defer func() {
					if recover() == nil {
						t.Errorf("%s: the failure of the parser was lost", config)
					}
				}()
				Parse(config, shared.Host())
			}()
		}
	}
}
