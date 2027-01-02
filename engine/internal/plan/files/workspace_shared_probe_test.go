package files

import (
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func TestWorkspaceAndDirectListingShareRecordedProbes(t *testing.T) {
	isolateWorkspaceGit(t)
	root := repositoryRoot(t)
	runCommand(t, root, "git", "init", "-q")
	capability := runGit(root, []string{"rev-parse", "--path-format=absolute", "--git-dir"}, defaultGitBuffer)
	if capability.status != 0 || !filepath.IsAbs(trimLineEnding(capability.stdout)) {
		t.Skip("Git lacks rev-parse --path-format=absolute")
	}
	runCommand(t, root, "git", "config", "core.ignorecase", "false")
	writeFiles(t, root, "index.ts")
	runCommand(t, root, "git", "add", "-f", "index.ts")

	tree := NewWorkingTree()
	source := WorkspaceSource(root, tree)
	start := make(chan struct{})
	var workers sync.WaitGroup
	var workspace, direct GitEntries
	var workspaceOK, directOK bool
	observed.Start()
	workers.Go(func() {
		<-start
		workspace, workspaceOK = source.GitEntries(root)
	})
	workers.Go(func() {
		<-start
		direct, directOK = tree.CleanListing(root)
	})
	close(start)
	workers.Wait()
	record := observed.Stop()
	if !workspaceOK || !directOK || !slices.Equal(workspace.Entries, []string{"index.ts"}) ||
		!slices.Equal(workspace.Entries, direct.Entries) {
		t.Fatalf("workspace %v (%v), direct %v (%v)", workspace, workspaceOK, direct, directOK)
	}

	var roots, configs int
	var config observed.Query
	for _, query := range record.Queries {
		if query.Runner != gitRunner {
			continue
		}
		switch query.Args[0] {
		case "rev-parse":
			if !slices.Contains(query.Args, "--path-format=absolute") {
				t.Fatalf("unexpected extra root check %v", query.Args)
			}
			roots++
		case "config":
			configs++
			config = query
		}
	}
	if roots != 1 || configs != 1 {
		t.Fatalf("expected one combined root and config pair, got %v", record.Queries)
	}
	checkConfigReplay(t, root, config)
}

func checkConfigReplay(t *testing.T, root string, config observed.Query) {
	t.Helper()
	runner := observed.RunnerNamed(config.Runner)
	if runner == nil {
		t.Fatalf("no runner for %q", config.Runner)
	}
	matches := func() bool {
		answer := runner(config.Directory, config.Args, config.Options)
		if answer.Failure != "" || answer.Status != 0 {
			t.Fatalf("config replay failed with status %d, %s", answer.Status, answer.Failure)
		}
		return answer.Digest() == config.Answer
	}
	if !matches() {
		t.Fatal("unchanged config did not match the recorded answer")
	}
	runCommand(t, root, "git", "config", "core.ignorecase", "true")
	if matches() {
		t.Fatal("config change did not invalidate the recorded answer")
	}
}
