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
}
