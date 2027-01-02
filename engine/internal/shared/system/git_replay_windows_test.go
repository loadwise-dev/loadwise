package system

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func TestRecordedGitLookupRechecksEarlierPathEntry(t *testing.T) {
	project, first, second := t.TempDir(), t.TempDir(), t.TempDir()
	candidate, installed := filepath.Join(first, "git.exe"), filepath.Join(second, "git.exe")
	t.Setenv("PATH", first+";"+second)
	if err := os.WriteFile(installed, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if GitExecutable(project) == "" {
		t.Fatal("failed to prime executable cache")
	}
	observed.Start()
	selected := GitExecutable(project)
	record := observed.Stop()
	if selected == "" || record.Paths[selected]&observed.Exists == 0 {
		t.Fatalf("selected executable was not recorded: %v", record.Paths)
	}
	if _, exists := record.Paths[candidate]; exists || len(record.Queries) != 1 || record.Taint != "" {
		t.Fatalf("expected an exact probe for the missing executable, got %+v", record)
	}
	query := record.Queries[0]
	if query.Runner != observed.MissingGitRunner || !slices.Equal(query.Args, []string{candidate}) {
		t.Fatalf("wrong executable probe: %+v", query)
	}
	if err := os.WriteFile(candidate, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	realCandidate, err := realpath(candidate)
	if err != nil {
		t.Fatal(err)
	}
	observed.Start()
	selected = GitExecutable(project)
	record = observed.Stop()
	if FileKey(selected) != FileKey(realCandidate) || len(record.Queries) != 0 {
		t.Fatalf("new recording retained old PATH selection: %q (want %q), %+v", selected, realCandidate, record)
	}
}

func TestGitLookupKeepsOtherObservationsAndUnknownFailures(t *testing.T) {
	first, denied, project := t.TempDir(), t.TempDir(), t.TempDir()
	candidate := filepath.Join(first, "git.exe")
	t.Setenv("PATH", first+";"+denied)
	original := realpath
	t.Cleanup(func() { realpath = original })
	realpath = func(path string) (string, error) {
		if path == filepath.Join(denied, "git.exe") {
			return "", os.ErrPermission
		}
		return original(path)
	}
	observed.Start()
	observed.Read(first)
	observed.Looked(candidate, os.ErrNotExist)
	GitExecutable(project)
	record := observed.Stop()
	if record.Paths[first]&observed.Content == 0 || record.Paths[candidate]&observed.Missing == 0 {
		t.Fatalf("dropped independent dependencies: %+v", record.Paths)
	}
	if record.Taint == "" || record.Paths[filepath.Join(denied, "git.exe")]&observed.Unanswered == 0 {
		t.Fatalf("treated access denied as missing: %+v", record)
	}
}
