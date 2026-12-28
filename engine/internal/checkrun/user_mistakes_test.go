package checkrun

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var mistakeFiles = map[string]string{
	"package.json":  `{"name":"p","version":"1.0.0"}`,
	"tsconfig.json": `{"compilerOptions":{"strict":true},"include":["src"]}`,
	"src/a.ts":      "export const count = 1;\n",
	"broken.json":   "garbage",
	"shape.json":    `{"version":2,"pillars":{}}`,
}

// A mistake of the user is named once in a sentence that says what to do, with nothing about a crash.
func TestAUserMistakeIsNamedOnce(t *testing.T) {
	const recreate = ". Fix the file, or delete it and record a new one with --write-baseline.\n"
	const missingRef = "--changed-since could not read git changes: Git cannot find the commit or branch `nope`. Check the name, " +
		"or fetch it first (for example `git fetch origin main`); in GitHub Actions set `fetch-depth: 0` on actions/checkout.\n"
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"missing ref, two source checkers", []string{"--only", "perf,rel", "--changed-since", "nope"}, missingRef},
		{"missing ref, with maintainability", []string{"--only", "perf,rel,maint", "--changed-since", "nope"}, missingRef},
		{"missing baseline", []string{"--only", "perf,rel,maint", "--baseline=none.json"},
			"Baseline not found: <project>/none.json. Create it with --write-baseline.\n"},
		{"broken baseline", []string{"--only", "perf,rel,maint", "--baseline=broken.json"},
			"Baseline file contains invalid JSON: <project>/broken.json" + recreate},
		{"baseline of another shape", []string{"--only", "rel", "--baseline=shape.json"},
			`Baseline must be { "version": 1, "pillars": { ... } }: <project>/shape.json` + recreate},
		{"baseline that is a folder", []string{"--only", "rel", "--baseline=src"},
			"The baseline path is a folder: <project>/src. Name a file in it, such as loadwise-baseline.json.\n"},
		{"write to a folder", []string{"--only", "rel,maint", "--write-baseline=src"},
			"The baseline path is a folder: <project>/src. Name a file in it, such as loadwise-baseline.json.\n"},
		{"write below a file", []string{"--only", "rel,maint", "--write-baseline=package.json/b.json"},
			"Cannot write the baseline to <project>/package.json/b.json: <project>/package.json is a file, not a folder. Choose another path.\n"},
		{"write deep below a file", []string{"--only", "maint", "--write-baseline=package.json/c/b.json"},
			"Cannot write the baseline to <project>/package.json/c/b.json: <project>/package.json is a file, not a folder. Choose another path.\n"},
		{"config that is a folder", []string{"--only", "rel", "--config", "src"},
			"The Loadwise config path is a folder: <project>/src. Name a JSON config file, such as loadwise.config.json.\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := writeProject(t, mistakeFiles)
			commitProject(t, project, modeCase{Files: mistakeFiles})
			result := runMode(t, project, test.args)
			stderr := strings.ReplaceAll(neutralPaths(result.Stderr, project), `\`, "/")
			if result.Code != invalidInputCode || stderr != test.want {
				t.Errorf("exit code %d, stderr\n%s\nwant\n%s", result.Code, stderr, test.want)
			}
		})
	}
}

// Only the known mistakes lose the line about crash reports.
func TestAnInternalErrorKeepsTheCrashLine(t *testing.T) {
	for _, message := range []string{"runtime error: index out of range", "Cannot write the engine reply",
		"--changed-since could not read git changes: git output exceeded maxBuffer",
		"Could not inspect the repository's git filters. Check Git configuration and permissions: context deadline exceeded"} {
		if !strings.Contains(failureLines(message), unexpectedErrorNote) {
			t.Errorf("%q is taken for a mistake of the user", message)
		}
	}
}

func TestAProjectPathTooLongForGitSaysSo(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows limits a working folder to 260 characters")
	}
	parent := writeProject(t, nil)
	name := strings.Repeat("d", 60)
	project := filepath.Join(parent, name, name, name, name, name)
	for file, contents := range mistakeFiles {
		target := filepath.Join(project, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Skip("this Windows cannot create long paths:", err)
		}
		if err := os.WriteFile(target, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	directory := filepath.Join(name, name, name, name, name)
	sentence := "The path of this folder is too long for Git: " + project +
		". Move the project to a folder with a shorter path and run Loadwise again."
	for _, scope := range [][]string{nil, {"--staged"}, {"--uncommitted"}, {"--changed-since", "HEAD"}} {
		result := runMode(t, parent, append([]string{directory, "--only", "perf,rel,maint"}, scope...))
		if result.Code != invalidInputCode || strings.Count("\n"+result.Stderr, "\n"+sentence+"\n") != 1 ||
			strings.Contains(result.Stderr, "git filters") || strings.Contains(result.Stderr, debugNote) ||
			strings.Contains(result.Stderr, unexpectedErrorNote) {
			t.Errorf("%v: exit code %d, stderr\n%s", scope, result.Code, result.Stderr)
		}
	}
}

func TestAReportWithoutACheckerNamesTheSkippedOnes(t *testing.T) {
	for checker, title := range map[string]string{"perf": "Performance", "rel": "Reliability", "sec": "Security"} {
		project := writeProject(t, map[string]string{"a.ts": "export const count = 1;\n"})
		result := runMode(t, project, []string{"--only", checker})
		if want := "\n" + title + " skipped (no tsconfig.json or jsconfig.json).\n"; result.Code != 0 || !strings.Contains(result.Stdout, want) {
			t.Errorf("exit code %d, stdout lacks %q:\n%s", result.Code, want, result.Stdout)
		}
	}
	several := runMode(t, writeProject(t, map[string]string{"a.ts": "export const count = 1;\n"}), []string{"--only", "perf,rel"})
	if want := "\nPerformance skipped (no tsconfig.json or jsconfig.json).\nReliability skipped (no tsconfig.json or jsconfig.json).\n"; !strings.Contains(several.Stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, several.Stdout)
	}
	checked := writeProject(t, mistakeFiles)
	if result := runMode(t, checked, []string{"--only", "rel"}); strings.Contains(result.Stdout, "skipped (") {
		t.Errorf("a checker that ran is called skipped:\n%s", result.Stdout)
	}
}

func TestHelpSaysWhichIncompleteScansFail(t *testing.T) {
	const want = "Exit codes: 0 passed, 1 findings met the threshold, 2 a checker failed, a file was skipped, or the input was wrong.\n" +
		"A checker skipped because there is no tsconfig.json or jsconfig.json does not change the exit code.\n"
	if !strings.Contains(checkUsage, want) {
		t.Errorf("help lacks %q", want)
	}
}

// `loadwise fix` prints the notes of each run it is given.
func TestTheRunsOfAFixNameAMistakeOnce(t *testing.T) {
	project := writeProject(t, mistakeFiles)
	commitProject(t, project, modeCase{Files: mistakeFiles})
	result := runMode(t, project, []string{"--json", "--runs", "--only", "perf,rel,maint", "--changed-since", "nope"})
	if count := strings.Count(result.Stdout, "Git cannot find the commit or branch"); count != 1 {
		t.Errorf("named %d times:\n%s", count, result.Stdout)
	}
}

func TestEmptyDirectoryStillValidatesBaseline(t *testing.T) {
	const recreate = ". Fix the file, or delete it and record a new one with --write-baseline.\n"
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"missing baseline", []string{"--only", "perf,rel,sec,a11y", "--baseline=none.json"},
			"Baseline not found: <project>/none.json. Create it with --write-baseline.\n"},
		{"broken baseline", []string{"--only", "perf,rel,sec,a11y", "--baseline=broken.json"},
			"Baseline file contains invalid JSON: <project>/broken.json" + recreate},
	} {
		t.Run(test.name, func(t *testing.T) {
			project := writeProject(t, map[string]string{"broken.json": "{not json"})
			result := runMode(t, project, test.args)
			stderr := strings.ReplaceAll(neutralPaths(result.Stderr, project), `\`, "/")
			if result.Code != invalidInputCode || stderr != test.want {
				t.Errorf("exit code %d, stderr\n%s\nwant\n%s", result.Code, stderr, test.want)
			}
		})
	}
}
