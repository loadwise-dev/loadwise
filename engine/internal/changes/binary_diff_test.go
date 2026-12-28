package changes

import (
	"slices"
	"testing"
)

// Git prints no hunks for UTF-16 source or a file marked `-diff`; its findings must not drop out of a changed-lines
// check.
func TestBinaryDiffKeepsTheWholeFile(t *testing.T) {
	diff := "diff --git a/new.ts b/new.ts\nnew file mode 100644\nindex 0000000..1111111\nBinary files /dev/null and b/new.ts differ\n" +
		"diff --git a/old.ts b/old.ts\nindex 1111111..2222222 100644\nBinary files a/old.ts and b/old.ts differ\n" +
		"diff --git \"a/q\\t.ts\" \"b/q\\t.ts\"\nindex 1111111..2222222 100644\nBinary files \"a/q\\t.ts\" and \"b/q\\t.ts\" differ\n"
	diff += "diff --git a/logo.png b/logo.png\nindex 1111111..2222222 100644\nBinary files a/logo.png and b/logo.png differ\n"
	changed := ParseChangedRanges(diff)
	want := []string{"new.ts", "old.ts", "q\t.ts"}
	if !slices.Equal(changed.Files, want) {
		t.Fatalf("files = %q, want %q", changed.Files, want)
	}
	for _, file := range want {
		if !slices.Equal(changed.Ranges[file], WholeFile()) {
			t.Errorf("%s: ranges = %v, want the whole file", file, changed.Ranges[file])
		}
	}
}
