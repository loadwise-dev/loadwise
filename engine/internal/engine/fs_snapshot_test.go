package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestScanFSSharesOneDiskSnapshot(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		text string
	}{
		{"empty", "", ""},
		{"utf8", "plain", "plain"},
		{"utf8-bom", "\xef\xbb\xbftext", "text"},
		{"utf16-le", "\xff\xfeA\x00", "A"},
		{"utf16-be", "\xfe\xff\x00A", "A"},
		// The BOM and two UTF-16 code units take as many bytes as the UTF-8 text.
		{"utf16-equal-length", "\xff\xfe\x2d\x4e\x2d\x4e", "中中"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := tspath.NormalizeSlashes(filepath.Join(t.TempDir(), "file.ts"))
			if err := os.WriteFile(path, []byte(testCase.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			shared := newDiskScanFS()
			first := newJobFS(shared, nil)
			raw, ok := first.ReadFileBytes(path)
			if !ok || !bytes.Equal(raw, []byte(testCase.raw)) {
				t.Fatalf("original bytes = %x, ok = %v", raw, ok)
			}
			if len(raw) > 0 {
				raw[0] ^= 0xff
			}
			if err := os.WriteFile(path, []byte("replacement"), 0o600); err != nil {
				t.Fatal(err)
			}
			second := newJobFS(shared, nil)
			if text, code := second.ReadFileOrFailure(path); code != "" || text != testCase.text {
				t.Fatalf("decoded = %q, code = %q", text, code)
			}
			if original, ok := second.ReadFileBytes(path); !ok || string(original) != testCase.raw {
				t.Fatalf("cached bytes = %x, ok = %v", original, ok)
			}
			sum := sha256.Sum256([]byte(testCase.raw))
			want := [2]string{path, hex.EncodeToString(sum[:])}
			for _, job := range []*jobFS{first, second} {
				if inputs := job.inputs(); inputs == nil || len(inputs.Files) != 1 || inputs.Files[0] != want {
					t.Fatalf("inputs = %#v, want one file %v", inputs, want)
				}
			}
		})
	}
}

func TestJobFSOmitInputsPreservesReadsAndVirtualScripts(t *testing.T) {
	directory := tspath.NormalizeSlashes(t.TempDir())
	path := directory + "/file.ts"
	if err := os.WriteFile(path, []byte("\xef\xbb\xbfsource"), 0o600); err != nil {
		t.Fatal(err)
	}
	shared := newDiskScanFS()
	shared.omitInputs = true
	virtual := directory + "/Widget.vue.ts"
	job := newJobFS(shared, [][2]string{{strings.ReplaceAll(virtual, "/", "\\"), "script"}})
	if !job.FileExists(path) || !job.DirectoryExists(directory) || job.Stat(path) == nil {
		t.Fatal("could not probe the source or directory")
	}
	if entries := job.GetAccessibleEntries(directory); len(entries.Files) != 1 || entries.Files[0] != "file.ts" {
		t.Fatalf("files = %v", entries.Files)
	}
	if resolved := job.Realpath(path); resolved == "" {
		t.Fatal("could not resolve the source")
	}
	if text, ok := job.ReadFile(path); !ok || text != "source" {
		t.Fatalf("source = %q, ok = %v", text, ok)
	}
	if raw, ok := job.ReadFileBytes(path); !ok || string(raw) != "\xef\xbb\xbfsource" {
		t.Fatalf("raw source = %x, ok = %v", raw, ok)
	}
	if text, ok := job.ReadFile(virtual); !ok || text != "script" || !job.FileExists(virtual) {
		t.Fatalf("virtual source = %q, ok = %v", text, ok)
	}
	if job.inputs() != nil || len(job.read)+len(job.probed)+len(job.listed)+len(job.linked) != 0 {
		t.Fatal("unexpected input tracking")
	}
	if job.content(path).digest != "" || job.listingOf(directory).digest != "" {
		t.Fatal("unexpected input digest")
	}
}

func TestVirtualScriptsRespectHostCaseSensitivity(t *testing.T) {
	const upper = "/repo/Widget.vue.ts"
	const lower = "/repo/widget.vue.ts"
	sensitive := newScanFS(vfstest.FromMap(map[string]string{}, true))
	scripts := [][2]string{{upper, "first"}, {lower, "second"}}
	distinct := newJobFS(sensitive, scripts)
	for _, script := range scripts {
		if text, ok := distinct.ReadFile(script[0]); !ok || text != script[1] {
			t.Errorf("read %s = %q, want %q", script[0], text, script[1])
		}
	}

	insensitive := newScanFS(vfstest.FromMap(map[string]string{}, false))
	folded := newJobFS(insensitive, [][2]string{{upper, "script"}})
	if text, ok := folded.ReadFile(lower); !ok || text != "script" || !folded.FileExists(lower) {
		t.Errorf("case-insensitive lookup of %s = %q, ok = %v", lower, text, ok)
	}

	// The planner uses JavaScript lowercasing, which expands İ to i plus a combining dot.
	distinctNames := newJobFS(insensitive, [][2]string{{"/repo/i\u0307tem.vue.ts", "dotted"}, {"/repo/item.vue.ts", "plain"}})
	if text, ok := distinctNames.ReadFile("/repo/İtem.vue.ts"); !ok || text != "dotted" {
		t.Errorf("the dotted component read the wrong script: %q, ok = %v", text, ok)
	}
}

func TestCachedRequestsRespectInputMode(t *testing.T) {
	const path = "/repo/source.ts"
	const missing = "/repo/missing.ts"
	const resolved = "/repo/other.ts"
	shared := newScanFS(vfstest.FromMap(map[string]string{path: "original", resolved: "other"}, true))
	shared.omitInputs = true
	shared.ReadFile(path)
	shared.ReadFile(missing)
	shared.Realpath(resolved)
	if shared.content(path).digest != "" {
		t.Fatal("untracked request calculated a digest")
	}
	tracked := shared.sibling()
	tracked.omitInputs = false
	tracked.watch = &inputWatch{}
	job := newJobFS(tracked, nil)
	job.ReadFileBytes(path)
	job.ReadFileOrFailure(missing)
	job.Realpath(resolved)
	sum := sha256.Sum256([]byte("original"))
	inputs := job.inputs()
	if len(inputs.Files) != 2 || inputs.Files[0] != [2]string{missing, ""} || inputs.Files[1] != [2]string{path, hex.EncodeToString(sum[:])} {
		t.Errorf("cached inputs = %+v", inputs)
	}
	seen := tracked.watch.snapshot()
	if len(seen.Files) != 2 || seen.Files[0] != missing || seen.Files[1] != path || len(seen.Probes) != 1 || seen.Probes[0] != resolved {
		t.Errorf("cached observations = %+v", seen)
	}
}

func TestDiskCacheSharesNativeSeparators(t *testing.T) {
	if filepath.Separator == '/' {
		t.Skip("no separate native separator")
	}
	directory := t.TempDir()
	native := filepath.Join(directory, "source.ts")
	slash := filepath.ToSlash(native)
	const original = "\xef\xbb\xbfsource"
	if err := os.WriteFile(native, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	shared := newDiskScanFS()
	shared.omitInputs = true
	shared.ReadFile(native)
	shared.GetAccessibleEntries(directory)
	if err := os.WriteFile(native, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "later.ts"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tracked := shared.sibling()
	tracked.omitInputs = false
	job := newJobFS(tracked, nil)
	if info := job.Stat(slash); info == nil || info.Size() != int64(len(original)) {
		t.Errorf("stat returned %v", info)
	}
	if raw, ok := job.ReadFileBytes(slash); !ok || string(raw) != original {
		t.Errorf("cached bytes = %q", raw)
	}
	if entries := job.GetAccessibleEntries(filepath.ToSlash(directory)); len(entries.Files) != 1 {
		t.Errorf("listing changed: %v", entries.Files)
	}
	sum := sha256.Sum256([]byte(original))
	if inputs := job.inputs(); len(inputs.Files) != 1 || inputs.Files[0] != [2]string{slash, hex.EncodeToString(sum[:])} {
		t.Errorf("cached bytes input = %+v", inputs)
	}
	fresh := newDiskScanFS()
	if text, ok := fresh.ReadFile(slash); !ok || text != "changed" || len(fresh.GetAccessibleEntries(directory).Files) != 2 {
		t.Error("a new scan reused the previous snapshot")
	}
}
