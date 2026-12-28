package rootowners

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// TestWorkspaces replays testdata/workspaces: each scenario.json lists scan entries with paths relative to its folder,
// and expected.json holds the reference entryRootOwners verdict for every root each entry's config lists.
func TestWorkspaces(t *testing.T) {
	scenarios, err := os.ReadDir("testdata/workspaces")
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range scenarios {
		t.Run(scenario.Name(), func(t *testing.T) {
			folder, err := filepath.Abs(filepath.Join("testdata/workspaces", scenario.Name()))
			if err != nil {
				t.Fatal(err)
			}
			var setup struct {
				Entries []struct {
					Config        string   `json:"config"`
					Scope         string   `json:"scope"`
					Companion     bool     `json:"companion"`
					ExcludedRoots []string `json:"excludedRoots"`
				} `json:"entries"`
			}
			var expected struct {
				Every bool     `json:"every"`
				Calls [][3]any `json:"calls"`
			}
			readJSON(t, filepath.Join(folder, "scenario.json"), &setup)
			readJSON(t, filepath.Join(folder, "expected.json"), &expected)

			entries := make([]workspace.ScanEntry, len(setup.Entries))
			for index, entry := range setup.Entries {
				entries[index] = workspace.ScanEntry{Config: filepath.Join(folder, entry.Config), Companion: entry.Companion}
				if entry.Scope != "" {
					entries[index].Scope = filepath.Join(folder, entry.Scope)
				}
				if entry.ExcludedRoots != nil {
					entries[index].ExcludedRoots = map[string]bool{}
					for _, file := range entry.ExcludedRoots {
						entries[index].ExcludedRoots[system.FileKey(filepath.Join(folder, file))] = true
					}
				}
			}
			host := tsconfig.OSHost(folder)
			parse := func(config string) (*tsconfig.Parsed, error) { return tsconfig.Parse(config, host) }
			plan := newOwners(entries, parse, host.ReadFile)
			if every := plan == nil; every != expected.Every {
				t.Errorf("analyzesEveryRoot = %v, Node %v", every, expected.Every)
			}
			analyzes := New(entries, parse, host.ReadFile)

			want := map[[2]string]bool{}
			for _, call := range expected.Calls {
				want[[2]string{call[0].(string), call[1].(string)}] = call[2].(bool)
			}
			calls := 0
			for _, entry := range entries {
				parsed, err := parse(entry.Config)
				if err != nil {
					t.Fatal(err)
				}
				config := relativeSlash(t, folder, entry.Config)
				for _, file := range parsed.FileNames {
					key := [2]string{config, relativeSlash(t, folder, file)}
					verdict, found := want[key]
					if !found {
						t.Errorf("%s lists %s, which Node's parse does not", key[0], key[1])
						continue
					}
					calls++
					if got := analyzes(entry.Config, file); got != verdict {
						t.Errorf("analyzesRoot(%s, %s) = %v, Node %v", key[0], key[1], got, verdict)
					}
					if got := analyzes(entry.Config, filepath.FromSlash(file)); got != verdict {
						t.Errorf("analyzesRoot(%s, native %s) = %v, Node %v", key[0], key[1], got, verdict)
					}
				}
			}
			if calls != len(expected.Calls) {
				t.Errorf("checked %d roots, Node listed %d", calls, len(expected.Calls))
			}
		})
	}
}

func readJSON(t *testing.T, file string, value any) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, value); err != nil {
		t.Fatal(err)
	}
}

func relativeSlash(t *testing.T, folder, file string) string {
	t.Helper()
	relative, err := filepath.Rel(folder, filepath.FromSlash(file))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(relative)
}
