package lwconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckRepeatedSelectors(t *testing.T) {
	root := t.TempDir()
	getenv := func(string) string { return "" }
	for _, flag := range []string{"--only", "--skip"} {
		options, err := ParseCommandLine([]string{"check", flag, "rel", flag + "=performance,perf"}, root, getenv)
		want, _ := SelectPillars(nil, nil)
		if flag == "--only" {
			want = []string{"perf", "rel"}
		} else {
			want = slices.DeleteFunc(want, func(name string) bool { return name == "perf" || name == "rel" })
		}
		if err != nil || !slices.Equal(options.Selected, want) {
			t.Fatalf("repeated %s selected %+v (%v), want %v", flag, options, err, want)
		}
		if _, err := ParseCommandLine([]string{"check", flag, "bad", flag, "perf"}, root, getenv); err == nil {
			t.Errorf("%s ignored invalid earlier value", flag)
		}
	}
}

func TestCheckRejectsFileWithScopeHint(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.ts"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	_, err := ParseCommandLine([]string{"check", "app.ts"}, root, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "folder") || !strings.Contains(err.Error(), "--changed-since") {
		t.Fatalf("expected an actionable project directory hint, got %v", err)
	}
}
