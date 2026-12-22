package checkrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The TypeScript engine is gone, so no usage may offer it.
func TestStandaloneUsageOffersOnlyTheGoEngine(t *testing.T) {
	for command, usage := range standaloneUsage {
		for _, gone := range []string{"TypeScript 6", "TypeScript 7", "--native", "auto|native", "JS engine", "--engine js"} {
			if strings.Contains(usage, gone) {
				t.Errorf("%s offers %q", command, gone)
			}
		}
	}
}

// The recordings in testdata/standalone are `loadwise <checker>` of the Node CLI, in the form of testdata/modes with
// the checker as the first argument.
func TestStandaloneMatchesNode(t *testing.T) {
	if filepath.Separator != '\\' {
		t.Skip("the recordings are Windows output")
	}
	recordings, err := filepath.Glob(filepath.Join("testdata", "standalone", "*.json"))
	if err != nil || len(recordings) == 0 {
		t.Fatal("no recordings", err)
	}
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, recording := range recordings {
		data, err := os.ReadFile(recording)
		if err != nil {
			t.Fatal(err)
		}
		var recorded modeCase
		if err := json.Unmarshal(data, &recorded); err != nil {
			t.Fatal(err)
		}
		t.Run(strings.TrimSuffix(filepath.Base(recording), ".json"), func(t *testing.T) {
			project := writeProject(t, recorded.Files)
			if recorded.Committed != nil {
				commitProject(t, project, recorded)
			}
			t.Chdir(project)
			result, err := RunStandalone(Options{Cwd: project, Argv: recorded.Args, PackageRoot: packageRoot,
				Getenv: modeEnvironment(t.TempDir())})
			if err != nil {
				t.Fatal(err)
			}
			if result.Code != recorded.Code {
				t.Errorf("exit code %d, want %d", result.Code, recorded.Code)
			}
			if difference := firstDifference(neutralPaths(result.Stdout, project), recorded.Stdout); difference != "" {
				t.Errorf("stdout %s", difference)
			}
			if difference := firstDifference(neutralPaths(result.Stderr, project), recorded.Stderr); difference != "" {
				t.Errorf("stderr %s", difference)
			}
		})
	}
}
