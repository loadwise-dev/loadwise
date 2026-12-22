package checkrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStandaloneUsageMatchesTypeScript(t *testing.T) {
	sources := map[string]struct{ file, opening string }{
		perfCommand:  {"shared/cli-arguments.ts", "const usage = `"},
		relCommand:   {"shared/usage/reliability.ts", "const reliabilityUsage = `"},
		a11yCommand:  {"shared/usage/accessibility.ts", "const accessibilityUsage = `"},
		secCommand:   {"security/cli.ts", "const usage = `"},
		maintCommand: {"maintainability/cli.ts", "const help = `"},
	}
	for command, source := range sources {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "lib", filepath.FromSlash(source.file)))
		if err != nil {
			t.Fatal(err)
		}
		_, after, found := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), source.opening)
		written, _, ended := strings.Cut(strings.ReplaceAll(after, "\\`", "\x00"), "`")
		if !found || !ended {
			t.Fatalf("no usage in %s", source.file)
		}
		if difference := firstDifference(standaloneUsage[command], strings.ReplaceAll(written, "\x00", "`")); difference != "" {
			t.Errorf("%s: %s", command, difference)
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
