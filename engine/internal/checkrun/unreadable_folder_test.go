package checkrun

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// denyListing keeps this account from listing folder until the test ends, or skips the test where it cannot.
func denyListing(t *testing.T, folder string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if output, err := exec.Command("icacls", folder, "/deny", "*S-1-1-0:(RD)").CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, output)
		}
		t.Cleanup(func() { exec.Command("icacls", folder, "/remove:d", "*S-1-1-0").Run() })
	} else {
		if err := os.Chmod(folder, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(folder, 0o755) })
	}
	if _, err := os.ReadDir(folder); err == nil {
		t.Skip("this account lists a folder it was denied (an administrator or root)")
	}
}

// skippedFolders are the entries of each checker's skippedFiles in a JSON report, as their last two path segments.
func skippedFolders(t *testing.T, result *Result) map[string][]string {
	t.Helper()
	var sections map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result.Stdout), &sections); err != nil {
		t.Fatalf("%v\n%s%s", err, result.Stdout, result.Stderr)
	}
	folders := map[string][]string{}
	for name, section := range sections {
		var report struct {
			SkippedFiles []struct{ File string } `json:"skippedFiles"`
		}
		if json.Unmarshal(section, &report) != nil {
			continue
		}
		for _, skipped := range report.SkippedFiles {
			segments := strings.Split(filepath.ToSlash(skipped.File), "/")
			folders[name] = append(folders[name], strings.Join(segments[max(0, len(segments)-2):], "/"))
		}
	}
	return folders
}

func TestAnUnreadableFolderOfACheckoutLeavesEveryCheckerIncomplete(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json": `{"name":"fixture"}`, "tsconfig.json": `{"include":["src"]}`,
		"src/a.ts": "export const a = 1;\n", "src/Page.tsx": "export const Page = () => <p>hi</p>;\n",
	})
	commitProject(t, project, modeCase{})
	locked := filepath.Join(project, "src", "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "b.ts"), []byte("export const b = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	denyListing(t, locked)
	result := runMode(t, project, []string{"--only", "perf,rel,maint,sec,a11y", "--json"})
	if result.Code != invalidInputCode {
		t.Errorf("exit %d\n%s", result.Code, result.Stderr)
	}
	if count := strings.Count(result.Stderr, "Could not list directory"); count != 1 || strings.Contains(result.Stderr, `\\`) {
		t.Errorf("the folder is noted %d times:\n%s", count, result.Stderr)
	}
	folders := skippedFolders(t, result)
	for _, checker := range []string{"performance", "reliability", "maintainability", "security", "accessibility"} {
		if got := folders[checker]; len(got) != 1 || got[0] != "src/locked" {
			t.Errorf("%s skipped %v, want src/locked once", checker, got)
		}
	}
	// The changed lines are elsewhere, so nothing in scope was left out.
	if err := os.WriteFile(filepath.Join(project, "src", "a.ts"), []byte("export const a = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result = runMode(t, project, []string{"--only", "perf,rel,maint", "--changed-since", "HEAD", "--json"})
	if folders := skippedFolders(t, result); result.Code != 0 || len(folders) != 0 {
		t.Errorf("changed lines: exit %d, skipped %v\n%s", result.Code, folders, result.Stderr)
	}
}

func TestAnUnreadableFileIsNotedOnce(t *testing.T) {
	project := writeProject(t, map[string]string{"package.json": `{"name":"fixture"}`, "tsconfig.json": `{"include":["src"]}`,
		"src/a.ts": "export const a = 1;\n", "src/closed.ts": "export const b = 1;\n"})
	closed := filepath.Join(project, "src", "closed.ts")
	if runtime.GOOS == "windows" {
		if output, err := exec.Command("icacls", closed, "/deny", "*S-1-1-0:(RD)").CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, output)
		}
		t.Cleanup(func() { exec.Command("icacls", closed, "/remove:d", "*S-1-1-0").Run() })
	} else if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(closed); err == nil {
		t.Skip("this account reads a file it was denied (an administrator or root)")
	}
	result := runMode(t, project, []string{"--only", "perf,rel,maint", "--json"})
	if count := strings.Count(result.Stderr, "Could not read source (E"); count != 1 || strings.Count(result.Stderr, "closed.ts") != 1 {
		t.Errorf("the file is noted %d times:\n%s", count, result.Stderr)
	}
}

// The sweep of scripts no config includes lists the checkout itself.
func TestAnUnreadableFolderOutsideTheConfigIsReported(t *testing.T) {
	project := writeProject(t, map[string]string{"package.json": `{"name":"fixture"}`, "tsconfig.json": `{"include":["src"]}`,
		"src/a.ts": "export const a = 1;\n", "scripts/x.js": "export const x = 1;\n", "scripts/locked/y.js": "export const y = 1;\n"})
	commitProject(t, project, modeCase{})
	denyListing(t, filepath.Join(project, "scripts", "locked"))
	result := runMode(t, project, []string{"--only", "rel", "--json"})
	if got := skippedFolders(t, result)["reliability"]; result.Code != invalidInputCode || len(got) != 1 || got[0] != "scripts/locked" {
		t.Errorf("exit %d, skipped %v\n%s", result.Code, got, result.Stderr)
	}
}

// Without a config these checkers do not run, and an unreadable folder may hold the config or the sources they miss.
func TestACheckerSkippedForLackOfAConfigNamesAnUnreadableFolder(t *testing.T) {
	project := writeProject(t, map[string]string{"readme.md": "hi\n", "src/a.ts": "export const a = 1;\n"})
	denyListing(t, filepath.Join(project, "src"))
	check := func() {
		for _, checkers := range []string{"rel", "sec", "rel,sec"} {
			result := runMode(t, project, []string{"--only", checkers})
			if strings.Count(result.Stderr, "Note: src: Could not list directory (E") != 1 {
				t.Errorf("--only %s: exit %d\n%s", checkers, result.Code, result.Stderr)
			}
		}
	}
	check()
	if output, err := exec.Command("git", "-C", project, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, output)
	}
	check()
}

// A checker run by itself limits its report to the changed lines as check does.
func TestAnUnreadableFolderOutsideTheChangeDoesNotFailACheckerAlone(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	project := lockedCheckout(t)
	if err := os.WriteFile(filepath.Join(project, "src", "a.ts"), []byte("export const a = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	for _, checker := range []string{"perf", "a11y"} {
		result, err := RunStandalone(Options{Cwd: project, Argv: []string{checker, "-p", ".", "--changed-since", "HEAD", "--json"},
			PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir())})
		if err != nil {
			t.Fatal(err)
		}
		if result.Code != 0 || strings.Contains(result.Stdout, "src/locked") {
			t.Errorf("%s: exit %d\n%s%s", checker, result.Code, result.Stdout, result.Stderr)
		}
	}
}
