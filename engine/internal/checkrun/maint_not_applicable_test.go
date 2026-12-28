package checkrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pageTemplate = "<template>\n  <div>hi</div>\n</template>\n"

type coverageStatus struct {
	Status, Reason string
	ExitCode       int
}

// maintenanceCoverage runs check over files and answers its exit status, its stderr and maintainability's coverage.
func maintenanceCoverage(t *testing.T, project string, args ...string) (int, string, coverageStatus) {
	t.Helper()
	result := runMode(t, project, append(args, "--json"))
	var report struct {
		Coverage map[string]coverageStatus `json:"_coverage"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v\n%s%s", err, result.Stdout, result.Stderr)
	}
	return result.Code, result.Stderr, report.Coverage["maintainability"]
}

func TestCheckOfAProjectWithoutScriptsLeavesMaintainabilityOut(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"vue":           {"src/App.vue": pageTemplate},
		"html":          {"index.html": "<!doctype html><html lang=\"en\"><title>x</title><body><p>hi</p></body></html>\n"},
		"with a config": {"src/App.vue": pageTemplate, "tsconfig.json": "{}"},
	} {
		t.Run(name, func(t *testing.T) {
			project := writeProject(t, files)
			code, stderr, coverage := maintenanceCoverage(t, project, "--only", "perf,rel,maint,a11y", "--fail-on", "all")
			if code != 0 || coverage.Status != "not-applicable" || coverage.Reason != noSupportedSources {
				t.Errorf("exit %d, coverage %+v\n%s", code, coverage, stderr)
			}
			if !strings.Contains(stderr, "skipped the maintainability checker") {
				t.Errorf("no note about maintainability:\n%s", stderr)
			}
			if printed := runMode(t, project, []string{"--only", "maint,a11y"}).Stdout; !strings.Contains(printed, "Maintainability skipped (no supported sources).") {
				t.Errorf("text report:\n%s", printed)
			}
		})
	}
}

func TestCheckOfAnEmptyFolderIsNotAFailure(t *testing.T) {
	code, stderr, coverage := maintenanceCoverage(t, writeProject(t, nil))
	if code != 0 || coverage.Status != "not-applicable" || coverage.Reason != noSupportedSources {
		t.Errorf("exit %d, coverage %+v\n%s", code, coverage, stderr)
	}
}

// A checker named itself was asked for, so having nothing to check is a mistake in the command.
func TestMaintOfAFolderWithoutSourcesStillFails(t *testing.T) {
	project := writeProject(t, map[string]string{"src/App.vue": pageTemplate})
	t.Chdir(project)
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	result, err := RunStandalone(Options{Cwd: project, Argv: []string{"maint", "--json"}, PackageRoot: packageRoot,
		Getenv: modeEnvironment(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	if result.Code != invalidInputCode || !strings.Contains(result.Stderr, "No supported source files or placement rules") {
		t.Errorf("exit %d\n%s", result.Code, result.Stderr)
	}
}

// A scan that missed the sources there are must not read as a project without any.
func TestAProjectWhoseSourcesWereMissedIsNotOneWithoutSources(t *testing.T) {
	const script = "export const a = 1;\n"
	incomplete := func(t *testing.T, folder string) {
		t.Helper()
		code, stderr, coverage := maintenanceCoverage(t, folder, "--only", "maint")
		if code != invalidInputCode || coverage.Status != "incomplete" {
			t.Errorf("exit %d, coverage %+v\n%s", code, coverage, stderr)
		}
	}
	t.Run("excluded by the settings", func(t *testing.T) {
		incomplete(t, writeProject(t, map[string]string{"src/a.ts": script, "src/App.vue": pageTemplate,
			"loadwise.config.json": `{"maintainability":{"exclude":["src"]}}`}))
	})
	t.Run("in a folder an outer repository ignores", func(t *testing.T) {
		project := writeProject(t, map[string]string{".gitignore": "play/\n", "play/src/a.ts": script})
		commitProject(t, project, modeCase{})
		incomplete(t, filepath.Join(project, "play"))
	})
	t.Run("behind a link out of the project", func(t *testing.T) {
		project := writeProject(t, map[string]string{"app/index.html": "<p>hi</p>\n", "docs/readme.md": "hi\n", "shared/a.ts": script})
		if err := os.Symlink(filepath.Join(project, "docs"), filepath.Join(project, "app", "docs")); err != nil {
			t.Skip("this account creates no links")
		}
		if code, stderr, coverage := maintenanceCoverage(t, filepath.Join(project, "app"), "--only", "maint"); code != 0 || coverage.Reason != noSupportedSources {
			t.Errorf("a link to a folder without sources: exit %d, coverage %+v\n%s", code, coverage, stderr)
		}
		if err := os.Symlink(filepath.Join(project, "shared"), filepath.Join(project, "app", "src")); err != nil {
			t.Fatal(err)
		}
		incomplete(t, filepath.Join(project, "app"))
	})
}

func TestAccessibilityAloneChecksTemplatesBesideAConfigWithoutScripts(t *testing.T) {
	project := writeProject(t, map[string]string{"src/App.vue": pageTemplate, "tsconfig.json": "{}"})
	for _, checkers := range []string{"a11y", "maint,a11y"} {
		result := runMode(t, project, []string{"--only", checkers})
		if result.Code != 0 || !strings.Contains(result.Stdout, "Accessibility: 1 file checked, 0 findings.") {
			t.Errorf("--only %s: exit %d\n%s%s", checkers, result.Code, result.Stdout, result.Stderr)
		}
	}
}

// Scripts may be in the folder that cannot be listed, so the check is incomplete and not without scripts.
func TestAnUnreadableFolderIsNotAProjectWithoutScripts(t *testing.T) {
	project := writeProject(t, map[string]string{"src/App.vue": pageTemplate, "src/locked/a.ts": "export const a = 1;\n"})
	commitProject(t, project, modeCase{})
	denyListing(t, filepath.Join(project, "src", "locked"))
	code, stderr, coverage := maintenanceCoverage(t, project, "--only", "maint")
	if code != invalidInputCode || coverage.Status != "incomplete" || !strings.Contains(stderr, "Could not list directory") {
		t.Errorf("exit %d, coverage %+v\n%s", code, coverage, stderr)
	}
}
