package workspace

import (
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// The shortcut of insideOrEqual must never change an answer of path.relative.
func TestInsideOrEqualAgreesWithPathRelative(t *testing.T) {
	root, err := filepath.Abs(string(filepath.Separator))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"a", "A", "ab", "a b", ".a", "..", ".", "", "k", "K", "\u212a", "é", "É"}
	paths := []string{"", ".", "a", root, filepath.VolumeName(root)}
	for _, first := range names {
		paths = append(paths, root+first, root+first+string(filepath.Separator), "a/"+first, root+"a/"+first)
		for _, second := range names {
			paths = append(paths, root+first+string(filepath.Separator)+second)
		}
	}
	for _, parent := range paths {
		for _, child := range paths {
			if got, want := insideOrEqual(parent, child), system.IsPathInsideOrEqual(parent, child); got != want {
				t.Fatalf("insideOrEqual(%q, %q) = %v, want %v", parent, child, got, want)
			}
		}
	}
}

func BenchmarkInsideOrEqualElsewhere(b *testing.B) {
	root, err := filepath.Abs(string(filepath.Separator))
	if err != nil {
		b.Fatal(err)
	}
	folder := filepath.Join(root, "Users", "someone", "AppData", "Local", "checkouts", "pipedream", "components")
	parent, child := filepath.Join(folder, "airtable_oauth"), filepath.Join(folder, "slack_bot")
	b.ReportAllocs()
	for b.Loop() {
		insideOrEqual(parent, child)
	}
}
