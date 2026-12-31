package fixhistory

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func recordApplied(t *testing.T, root, id string, updates []FileUpdate) string {
	t.Helper()
	runID, err := RecordBulk(root, BulkResult{Applied: []*jsv.Object{finding(t, id, "a.ts")}}, updates, nil, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	return runID
}

func enable(t *testing.T, root string) {
	t.Helper()
	if _, err := Enable(root); err != nil {
		t.Fatal(err)
	}
}

func requireEnabled(t *testing.T, root, expected string) {
	t.Helper()
	if text := report(t, root); !strings.HasPrefix(text, `{"enabled":`+expected) {
		t.Errorf("%s: %s, expected enabled %s", root, text, expected)
	}
}

// Without Git a package keeps its own history. Once the repository root has one, both are read, and new runs of the
// package go to the root.
func TestPackageHistoryIsReadWithTheRepositoryHistory(t *testing.T) {
	root, _ := project(t)
	app := filepath.Join(root, "packages", "app")
	write(t, filepath.Join(app, "package.json"), "{}")
	write(t, filepath.Join(app, "a.ts"), "updated\n")
	before := "original\n"
	receipt := recordApplied(t, app, "before-git", []FileUpdate{{File: filepath.Join(app, "a.ts"), Before: &before, After: "updated\n"}})
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	enable(t, root)
	recordApplied(t, app, "after-git", nil)
	if text := report(t, root); !strings.Contains(text, `"id":"after-git"`) {
		t.Error("the repository root does not see a run of its package:", text)
	}
	text := report(t, app)
	first, second := strings.Index(text, `"id":"before-git"`), strings.Index(text, `"id":"after-git"`)
	if first < 0 || second < first {
		t.Error("the package does not see both runs in order:", text)
	}
	if _, err := ReadReversal(app, receipt); err != nil {
		t.Error("the receipt from before Git is lost:", err)
	}
}

// Projects below a home folder that is a repository, or below one that holds the state folder, share no history.
func TestUnrelatedProjectsShareNoHistory(t *testing.T) {
	for _, setting := range []string{"HOME", "state"} {
		t.Run(setting, func(t *testing.T) {
			root, _ := project(t)
			outer := filepath.Dir(root)
			sibling := filepath.Join(outer, "sibling")
			write(t, filepath.Join(sibling, "package.json"), "{}")
			if err := os.Mkdir(filepath.Join(outer, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			if setting == "HOME" {
				elsewhere := t.TempDir()
				for name, value := range map[string]string{"HOME": outer, "USERPROFILE": outer, "LOCALAPPDATA": elsewhere, "XDG_STATE_HOME": elsewhere} {
					t.Setenv(name, value)
				}
			}
			enable(t, root)
			requireEnabled(t, root, "true")
			requireEnabled(t, sibling, "false")
		})
	}
}
