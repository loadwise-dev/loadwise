package replay

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func TestGitPathProbesDoNotStartChildProcesses(t *testing.T) {
	useFakeGit(t, "")
	record := &observed.Record{}
	for i := range maxQueries {
		record.Queries = append(record.Queries, observed.Query{Runner: fakeGit.runner, Args: []string{"config", fmt.Sprint(i)}})
	}
	probe := observed.Query{Runner: observed.MissingGitRunner, Args: []string{filepath.Join(t.TempDir(), "git.exe")}}
	record.Queries = append(record.Queries, probe)
	if queries, err := repeatableQueries(record, nil); err != nil || len(queries) != maxQueries+1 {
		t.Fatalf("expected probes alongside all commands, got %d, %v", len(queries), err)
	}
	record.Queries = append(record.Queries, observed.Query{Runner: fakeGit.runner, Args: []string{"rev-parse", "HEAD"}})
	if _, err := repeatableQueries(record, nil); err == nil {
		t.Fatal("accepted too many child processes")
	}
}

func TestGitPathBudgetIncludesFollowedInputs(t *testing.T) {
	useFakeGit(t, "")
	probe := observed.Query{Runner: observed.MissingGitRunner, Args: []string{filepath.Join(t.TempDir(), "git.exe")}}
	listing := observed.Query{Runner: fakeGit.runner, Args: []string{"ls-files", "--others"}}
	paths := make(map[string]observed.Kind, maxObservedPaths)
	for index := range maxObservedPaths - 2 {
		paths[strconv.Itoa(index)] = observed.Exists
	}
	record := &observed.Record{Paths: paths, Queries: []observed.Query{probe, listing}}
	// One overlapping path, one new path and the probe reach the exact limit.
	extra := map[string]observed.Kind{"0": observed.Content, "new": observed.Content}
	followed := map[string]*inputs{identityOf(listing): {paths: extra}}
	if _, err := repeatableQueries(record, followed); err != nil {
		t.Fatalf("overlap counted twice: %v", err)
	}
	extra["overflow"] = observed.Content
	want := fmt.Sprintf("%d input paths", maxObservedPaths+1)
	for range 2 {
		delete(paths, "new")
		delete(paths, "overflow")
		if _, err := repeatableQueries(record, followed); err == nil || err.Error() != want {
			t.Fatalf("got %v, want %s", err, want)
		}
		record.Queries[0], record.Queries[1] = record.Queries[1], record.Queries[0]
	}
}

func TestReplayInvalidatesNewGitCandidate(t *testing.T) {
	first := filepath.Join(t.TempDir(), "git.exe")
	second := filepath.Join(t.TempDir(), "git.exe")
	observed.Start()
	observed.Asked(observed.MissingGitRunner, "", []string{first, second}, "", observed.Answer{})
	queries, err := repeatableQueries(observed.Stop(), nil)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := decodeEntry((&entry{manifest: manifest{queries: queries}}).encode())
	if err != nil {
		t.Fatal(err)
	}
	if what := stored.manifest.changed(); what != "" {
		t.Fatalf("unchanged probes rejected: %s", what)
	}
	if err := os.WriteFile(second, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if what := stored.manifest.changed(); what == "" {
		t.Fatal("new Git executable did not invalidate stored result")
	}
}
