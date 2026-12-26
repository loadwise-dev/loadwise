package engine

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestWatchInputsReadsAndProbes(t *testing.T) {
	shared := newScanFS(vfstest.FromMap(map[string]*fstest.MapFile{
		"/repo/src.ts":     {Data: []byte("source")},
		"/repo/link":       {Mode: fs.ModeSymlink, Data: []byte("/repo/target.ts")},
		"/repo/target.ts":  {Data: []byte("target")},
		"/x/custom.schema": {Data: []byte("schema")},
	}, true))
	shared.watch = &inputWatch{}
	shared.omitInputs = true
	const virtual = "/repo/Component.vue.ts"
	job := newJobFS(shared, [][2]string{{virtual, "overlay"}})
	if !job.FileExists("/repo/src.ts") || job.FileExists("/repo/missing.ts") ||
		!shared.DirectoryExists("/repo") || shared.DirectoryExists("/absent") {
		t.Fatal("watch changed an existence probe")
	}
	shared.ReadFile("/repo/policy.json")
	job.ReadFileOrFailure("/repo/config.json")
	job.ReadFileBytes("/repo/src.ts")
	job.Stat("/repo/unknown")
	job.Realpath("/repo/link")
	job.Realpath("/x/custom.schema")
	job.ReadFile("/x/custom.schema")
	job.FileExists("/x/missing.schema")
	if job.FileExists("/x") {
		t.Fatal("a directory matched a file probe")
	}
	job.Stat("/x")
	job.FileExists(virtual)
	job.ReadFile(virtual)
	job.Stat(virtual)
	job.Realpath(virtual)
	want := &protocol.ObservedInputs{
		Files: []string{"/repo/config.json", "/repo/missing.ts", "/repo/policy.json", "/repo/src.ts",
			"/repo/unknown", "/x/custom.schema", "/x/missing.schema"},
		Listings: []string{},
		Probes:   []string{"/absent", "/repo", "/repo/link", "/repo/target.ts", "/x"},
	}
	if got := shared.watch.snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("observed %+v, want %+v", got, want)
	}
	if job.inputs() != nil || shared.content("/repo/src.ts").digest != "" {
		t.Fatal("watching the whole request enabled per-job hashing")
	}
}

func TestWatchInputsListingsAndUncachedReads(t *testing.T) {
	disk := vfstest.FromMap(map[string]string{"/repo/sub/file.ts": "first"}, true)
	shared := newScanFS(disk)
	shared.watch = &inputWatch{}
	job := newJobFS(shared, nil)
	job.GetAccessibleEntries("/absent/")
	if err := job.WalkDir("/repo", func(string, vfs.DirEntry, error) error { return nil }); err != nil {
		t.Fatal(err)
	}
	const file = "/repo/sub/file.ts"
	job.ReadFile(file)
	if err := disk.WriteFile(file, "second"); err != nil {
		t.Fatal(err)
	}
	direct := shared.UncachedFS()
	if current, _ := direct.ReadFile(file); current != "second" {
		t.Fatalf("uncached read returned %q", current)
	}
	direct.Stat("/repo/probe")
	direct.DirectoryExists("/external")
	direct.DirectoryExists("/another")
	direct.GetAccessibleEntries("/external")
	want := &protocol.ObservedInputs{
		Files:    []string{"/repo/probe", file},
		Listings: []string{"/absent", "/external", "/repo", "/repo/sub"},
		Probes:   []string{"/another"},
	}
	if got := shared.watch.snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("observed %+v, want %+v", got, want)
	}
	if inputs := job.inputs(); inputs == nil || len(inputs.Files) != 1 {
		t.Fatal("aggregate observation changed legacy per-job input tracking")
	}
}

func TestUncachedDiskMetadataAndListings(t *testing.T) {
	for _, mode := range []string{"watched", "unwatched"} {
		t.Run(mode, func(t *testing.T) {
			directory := filepath.ToSlash(t.TempDir())
			source := directory + "/source.ts"
			const original = "first"
			const changed = "longer source"
			if err := os.WriteFile(source, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			shared := newDiskScanFS()
			if mode == "watched" {
				shared.watch = &inputWatch{}
			}
			direct := shared.UncachedFS()
			if info := direct.Stat(source); info == nil || info.Size() != int64(len(original)) {
				t.Fatalf("initial metadata = %v", info)
			}
			if files := direct.GetAccessibleEntries(directory).Files; !slices.Equal(files, []string{"source.ts"}) {
				t.Fatalf("initial listing = %v", files)
			}
			if err := os.WriteFile(source, []byte(changed), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(directory+"/importer.ts", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if info := direct.Stat(source); info == nil || info.Size() != int64(len(changed)) {
				t.Errorf("updated metadata = %v", info)
			}
			if files := direct.GetAccessibleEntries(directory).Files; !slices.Contains(files, "importer.ts") {
				t.Errorf("updated listing = %v", files)
			}
			if mode == "watched" {
				observed := shared.watch.snapshot()
				if !slices.Equal(observed.Files, []string{source}) || !slices.Equal(observed.Listings, []string{directory}) {
					t.Errorf("missing direct observations: %+v", observed)
				}
			}
		})
	}
}

func TestWatchInputsSharedAcrossIndependentKinds(t *testing.T) {
	request := &protocol.Request{WatchInputs: true, OmitInputs: true}
	run := &scanRun{request: request}
	var workers sync.WaitGroup
	for _, kind := range []string{"maint", "markup"} {
		shared := newScanFS(vfstest.FromMap(map[string]string{"/source": kind}, true))
		run.newScan(request, shared)
		for range 4 {
			worker := &kindFS{scanFS: shared}
			workers.Go(func() {
				if source, ok := worker.ReadFile("/source"); !ok || source != kind {
					t.Errorf("%s worker read %q", kind, source)
				}
				worker.FileExists("/" + kind)
				worker.Realpath("/source")
				worker.DirectoryExists("/shared")
				worker.GetAccessibleEntries("/shared")
			})
		}
	}
	workers.Wait()
	want := &protocol.ObservedInputs{
		Files:    []string{"/maint", "/markup", "/source"},
		Listings: []string{"/shared"},
		Probes:   []string{},
	}
	if got := run.watch.snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("observed %+v, want %+v", got, want)
	}
}

func TestWatchInputsDoneReply(t *testing.T) {
	request := &protocol.Request{Version: protocol.Version, OmitInputs: true}
	if done := runReplies(t, request)[1]; done.ObservedInputs != nil {
		t.Fatalf("unexpected watches in legacy request: %+v", done.ObservedInputs)
	}
	request.WatchInputs = true
	empty := &protocol.ObservedInputs{Files: []string{}, Listings: []string{}, Probes: []string{}}
	if done := runReplies(t, request)[1]; !reflect.DeepEqual(done.ObservedInputs, empty) {
		t.Fatalf("expected empty arrays, got %+v", done.ObservedInputs)
	}
	root := filepath.ToSlash(t.TempDir())
	astro, missing := root+"/page.astro", root+"/source.ts"
	payload, err := json.Marshal(markupInput{
		Mode: markupA11y, Files: []string{astro}, AstroErrors: map[string]string{astro: "failed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	request.CurrentDirectory = root
	request.Standalone = []string{missing}
	request.Scans = []protocol.ScanRequest{{Kind: "markup", Payload: payload}}
	replies := runReplies(t, request)
	if len(replies) != 4 || replies[1].Kind != "standalone" || replies[2].Kind != "scan" {
		t.Fatalf("expected standalone and markup replies, got %+v", replies)
	}
	for _, reply := range replies[:3] {
		if reply.ObservedInputs != nil {
			t.Fatalf("unexpected watches on %s", reply.Kind)
		}
	}
	want := &protocol.ObservedInputs{Files: []string{astro, missing}, Listings: []string{}, Probes: []string{}}
	if done := replies[3]; done.Kind != "done" || !reflect.DeepEqual(done.ObservedInputs, want) {
		t.Fatalf("got %s with %+v, want done with %+v", done.Kind, done.ObservedInputs, want)
	}
}
