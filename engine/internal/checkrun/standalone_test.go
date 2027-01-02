package checkrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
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

func TestDashLeadingProjectHintRoundTrips(t *testing.T) {
	const suggestion = "--project=-XYZ"
	for _, flag := range []string{"-p", "--project"} {
		_, err := parseStandalone(perfCommand, []string{flag, "-XYZ"}, false)
		want := "Option '" + flag + "' argument is ambiguous.\nDid you forget to specify the option argument for '" + flag +
			"'?\nTo specify an option argument starting with a dash use '" + suggestion + "'."
		if err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %q", flag, err, want)
		}
	}
	args, err := parseStandalone(perfCommand, []string{suggestion}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := args.Strings["project"]; got != "-XYZ" {
		t.Errorf("%s selected %q, want -XYZ", suggestion, got)
	}
}

func TestStandaloneUsageShowsSupportedWatchCommands(t *testing.T) {
	for command, usage := range standaloneUsage {
		for _, option := range standaloneOptionTable(command) {
			if option.Name == "watch" && !strings.Contains(usage, "loadwise "+command+" --watch") {
				t.Errorf("%s accepts --watch but omits it from help", command)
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
		if err := json.Unmarshal(winrecording.Version(data), &recorded); err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(recording), ".json")
		t.Run(name, func(t *testing.T) {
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
			want := recorded.Stdout
			if name == "changed-since" {
				// The Node recording gave commit instructions for a review-only finding.
				// Keep its exact finding line and expect the same reason as the full perf report.
				const advice = "\n  dismiss: // loadwise-reviewed prisma-query-in-loop -- <reason>\n" +
					"1 new finding(s) in changed lines. Resolve the findings, then `git add` the files and commit again.\n"
				want = "Needs review (lower confidence): 1 finding(s)\n" + strings.TrimSuffix(want, advice) +
					" (" + ruledata.Policy().UnprovenRuleReason + ")\nThese lower-confidence findings do not affect the exit code.\n"
			}
			if difference := firstDifference(neutralPaths(result.Stdout, project), want); difference != "" {
				t.Errorf("stdout %s", difference)
			}
			if difference := firstDifference(neutralPaths(result.Stderr, project), recorded.Stderr); difference != "" {
				t.Errorf("stderr %s", difference)
			}
		})
	}
}

// A setting with a wrong value is the user's to correct, so it asks for no crash report and sends none.
func TestAWrongWorkerSettingIsNoCrash(t *testing.T) {
	project := writeProject(t, map[string]string{"index.ts": "export const count = 1;\n"})
	t.Chdir(project)
	for _, reporting := range []string{"", "1"} {
		environment := modeEnvironment(t.TempDir())
		result, err := RunStandalone(Options{Cwd: project, Argv: []string{"maint", "--json"}, PackageRoot: filepath.Join(project, "none"),
			Getenv: func(name string) string {
				switch name {
				case "LOADWISE_MAINT_WORKERS":
					return "bogus"
				case "LOADWISE_CRASH_REPORTS":
					return reporting
				}
				return environment(name)
			}})
		if err != nil {
			t.Fatal(err)
		}
		if want := "LOADWISE_MAINT_WORKERS must be a positive integer.\n"; result.Stderr != want || result.Code != invalidInputExitCode || result.Launcher.CrashReport {
			t.Errorf("reports %q: stderr %q, exit code %d, crash report %t", reporting, result.Stderr, result.Code, result.Launcher.CrashReport)
		}
	}
}
