package plan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestPackageConfigsStartEarlyOnlyForAWholeProjectWithoutAConfig(t *testing.T) {
	options := Options{Engine: func(*protocol.Request) ([]*protocol.Reply, error) { return nil, nil }}
	for name, testCase := range map[string]struct {
		config string
		change func(*lwconfig.CheckOptions)
		wanted bool
	}{
		"no config":             {wanted: true},
		"own tsconfig":          {config: "tsconfig.json"},
		"own jsconfig":          {config: "jsconfig.json"},
		"maintainability alone": {change: func(check *lwconfig.CheckOptions) { check.Selected = []string{"maint"} }},
		"selected packages":     {change: func(check *lwconfig.CheckOptions) { check.Values.Workspace = []string{"web"} }},
		"changed lines": {change: func(check *lwconfig.CheckOptions) {
			check.IsChangedFile = func(string) bool { return true }
		}},
	} {
		root := t.TempDir()
		if testCase.config != "" {
			if err := os.WriteFile(filepath.Join(root, testCase.config), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		check := &lwconfig.CheckOptions{Directory: root, Selected: []string{"perf", "maint"}, Settings: &lwconfig.Settings{}}
		if testCase.change != nil {
			testCase.change(check)
		}
		start := options.startEarlyConfigs(check, tsconfig.NewSharedParses(root, files.NewDirectories(), nil))
		if (start != nil) != testCase.wanted {
			t.Errorf("%s: package configs wanted early: %v", name, start != nil)
		}
	}
}

type brokenGitSource struct{ asked int }

func (source *brokenGitSource) GitEntries(string) (files.GitEntries, bool) {
	source.asked++
	panic("injected")
}

func TestAPanicOfTheEarlyListingIsLeftToTheNextListing(t *testing.T) {
	source := &brokenGitSource{}
	(&lister{source: source}).prepare(t.TempDir())
	if source.asked != 1 {
		t.Errorf("listed %d times", source.asked)
	}
}
