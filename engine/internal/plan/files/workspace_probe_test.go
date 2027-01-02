package files

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func isolateWorkspaceGit(t *testing.T) {
	t.Helper()
	for _, name := range listingOverrides {
		if _, set := os.LookupEnv(name); set {
			// Setenv arranges restoration. An empty value still disables native listing.
			t.Setenv(name, "")
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	config := t.TempDir()
	writeFiles(t, config, "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(config, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
}

func TestWorkspaceRootQueries(t *testing.T) {
	isolateWorkspaceGit(t)
	root := repositoryRoot(t)
	runCommand(t, root, "git", "init", "-q")
	writeFiles(t, root, "index.ts")
	runCommand(t, root, "git", "add", "-f", "index.ts")
	capability := runGit(root, []string{"rev-parse", "--path-format=absolute", "--git-dir"}, defaultGitBuffer)
	for _, mode := range []string{"native", "linked", "explicit", "override", "unsupported", "malformed", "relative index", "relative common"} {
		t.Run(mode, func(t *testing.T) {
			tree := NewWorkingTree()
			scope, expected := root, "index.ts"
			native := mode == "native" || mode == "linked"
			if native && (capability.status != 0 || !filepath.IsAbs(trimLineEnding(capability.stdout))) {
				t.Skip("Git lacks rev-parse --path-format=absolute")
			}
			switch mode {
			case "linked":
				scope, expected = filepath.Join(repositoryRoot(t), "linked"), "linked.ts"
				runCommand(t, root, "git", "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "Fixture")
				runCommand(t, root, "git", "worktree", "add", "--detach", "-q", scope, "HEAD")
				runCommand(t, scope, "git", "mv", "index.ts", expected)
			case "explicit":
				tree.GitUntracked = true
			case "override":
				t.Setenv("GIT_LITERAL_PATHSPECS", "1")
			case "unsupported":
				tree.probes[root] = func() (gitResult, gitResult) { return gitResult{status: 129}, gitResult{} }
			case "relative index", "relative common":
				indexDir, commonDir := filepath.Join(root, ".git"), filepath.Join(root, ".git")
				if mode == "relative index" {
					indexDir = ".git"
				} else {
					commonDir = ".git"
				}
				tree.probes[root] = func() (gitResult, gitResult) {
					return gitResult{stdout: root + "\n" + indexDir + "\n" + commonDir + "\n\n"}, gitResult{}
				}
			case "malformed":
				tree.probes[root] = func() (gitResult, gitResult) { return gitResult{stdout: "--path-format=absolute\n"}, gitResult{} }
			}

			observed.Start()
			entries, ok := WorkspaceSource(scope, tree).GitEntries(scope)
			record := observed.Stop()
			if !ok || !slices.Equal(entries.Entries, []string{expected}) {
				t.Fatalf("workspace returned %v, %v", entries, ok)
			}
			var roots, combined, configs, listings int
			for _, query := range record.Queries {
				if query.Runner != gitRunner {
					continue
				}
				switch query.Args[0] {
				case "rev-parse":
					if slices.Contains(query.Args, "--path-format=absolute") {
						combined++
					} else if slices.Contains(query.Args, "--show-toplevel") {
						roots++
					}
				case "config":
					configs++
				case "ls-files":
					listings++
				}
			}
			if native {
				if combined != 1 || configs != 1 || roots != 0 {
					t.Errorf("expected a single combined query and config, got %v", record.Queries)
				}
			} else if combined != 0 || configs != 0 || roots != 1 || listings != 1 {
				t.Errorf("expected a separate root query and Git listing, got %v", record.Queries)
			}
		})
	}
}

func TestRejectedWorkspaceRootDoesNotStartListing(t *testing.T) {
	isolateWorkspaceGit(t)
	root := t.TempDir()
	gitDir := filepath.Join(root, "other", ".git")
	for name, top := range map[string]gitResult{
		"other root": {stdout: filepath.Join(root, "other") + "\n" + gitDir + "\n" + gitDir + "\n\n"},
		"timeout":    {status: -1, err: system.ErrGitTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			tree := NewWorkingTree()
			tree.probes[root] = func() (gitResult, gitResult) { return top, gitResult{} }
			source := &workspaceSource{tree: tree}
			observed.Start()
			inventory := source.repositoryEntries(root, root)
			record := observed.Stop()
			if inventory != nil || len(tree.listings) != 0 || len(record.Queries) != 0 {
				t.Fatalf("rejected root caused a listing or retry, queries %v", record.Queries)
			}
		})
	}
}
