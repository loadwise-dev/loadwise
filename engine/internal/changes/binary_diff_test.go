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

func TestBinaryDiffHandlesAndBSlashInFilename(t *testing.T) {
	diff := "diff --git a/src/a and b/c.ts b/src/a and b/c.ts\n" +
		"index 1111111..2222222 100644\n" +
		"Binary files a/src/a and b/c.ts and b/src/a and b/c.ts differ\n" +
		"diff --git a/old.ts b/src/x and b/y.ts\n" +
		"similarity index 100%\n" +
		"rename from old.ts\n" +
		"rename to src/x and b/y.ts\n" +
		"Binary files a/old.ts and b/src/x and b/y.ts differ\n"
	changed := ParseChangedRanges(diff)
	want := []string{"src/a and b/c.ts", "src/x and b/y.ts"}
	if !slices.Equal(changed.Files, want) {
		t.Fatalf("files = %q, want %q", changed.Files, want)
	}
	for _, file := range want {
		if !slices.Equal(changed.Ranges[file], WholeFile()) {
			t.Errorf("%s: ranges = %v, want the whole file", file, changed.Ranges[file])
		}
	}
}
