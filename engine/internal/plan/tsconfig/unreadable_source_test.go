package tsconfig

import (
	"io/fs"
	"slices"
	"testing"
)

func TestUnreadableSourceDirectoryCoverage(t *testing.T) {
	host := OSHost("/repo").(*osHost)
	done := make(chan struct{})
	close(done)
	host.listings["/repo"] = &listingResult{done: done, entries: []DirEntry{
		{Name: "main.ts", Kind: EntryFile},
		{Name: "denied", Kind: EntryDirectory},
		{Name: "ignored", Kind: EntryDirectory},
	}}
	host.listings["/repo/denied"] = &listingResult{done: done, err: fs.ErrPermission}
	host.listings["/repo/ignored"] = &listingResult{done: done, err: fs.ErrPermission}
	host.listings["/optional"] = &listingResult{done: done, err: fs.ErrNotExist}
	for range 2 {
		files := readDirectory(host, "/repo", []string{".ts"}, []string{"ignored"}, []string{"**/*"})
		if !slices.Equal(files, []string{"/repo/main.ts"}) {
			t.Fatalf("files = %v", files)
		}
		readDirectory(host, "/optional", []string{".ts"}, nil, nil)
	}
	failures := host.SourceDirectoryFailures()
	if len(failures) != 1 || failures["/repo/denied"] != fs.ErrPermission {
		t.Fatalf("failures = %v", failures)
	}
}
