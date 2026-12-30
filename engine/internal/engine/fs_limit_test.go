package engine

import (
	"os"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestLoadFileUpToRemembersOversizeUntilLimitAllowsRead(t *testing.T) {
	file := tspath.NormalizeSlashes(t.TempDir()) + "/page.md"
	if err := os.WriteFile(file, []byte("large"), 0o600); err != nil {
		t.Fatal(err)
	}
	scan := newDiskScanFS()
	scan.LoadFileUpTo(file, 3)
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	sibling := scan.sibling()
	for _, limit := range []int64{3, 2, 4} {
		sibling.LoadFileUpTo(file, limit)
		if _, loaded := scan.contents.Load(scan.diskKey(file)); loaded {
			t.Fatalf("opened oversized file again at limit %d", limit)
		}
	}
	sibling.LoadFileUpTo(file, 5)
	if _, loaded := scan.contents.Load(scan.diskKey(file)); !loaded {
		t.Fatal("did not load file with sufficient limit")
	}
}

func TestLoadFileUpToAnswersSizeAndTextFromOneOpen(t *testing.T) {
	directory := tspath.NormalizeSlashes(t.TempDir())
	small, large, missing := directory+"/small.md", directory+"/large.md", directory+"/missing.md"
	const limit = 8
	write := func(file, text string) {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(small, strings.Repeat("a", limit))
	write(large, strings.Repeat("b", limit+1))
	job := newJobFS(newDiskScanFS(), nil)
	for _, file := range []string{small, large, missing} {
		job.LoadFileUpTo(file, limit)
	}
	write(small, "a later and longer text")
	if info := job.Stat(small); info == nil || info.Size() != limit {
		t.Errorf("stat of the small file = %v", info)
	}
	if text, ok := job.ReadFile(small); !ok || text != strings.Repeat("a", limit) {
		t.Errorf("text of the small file = %q, %v", text, ok)
	}
	if _, cached := job.contents.Load(job.diskKey(large)); cached {
		t.Error("the large file was read")
	}
	if text, ok := job.ReadFile(large); !ok || len(text) != limit+1 {
		t.Errorf("a full read of the large file = %q, %v", text, ok)
	}
	if info := job.Stat(missing); info != nil {
		t.Errorf("stat of the missing file = %v", info)
	}
}
