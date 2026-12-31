package checkrun

// The behaviour of test/shared/baseline-prune.test.ts.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const pruneTsconfig = `{"compilerOptions":{"strict":true},"include":["*.ts"]}`

func swallowing(name string) string {
	return "export function " + name + "(text: string) {\n  try { return JSON.parse(text); } catch {}\n}\n"
}

func runPrune(t *testing.T, project string, args ...string) *Result {
	t.Helper()
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	result, err := RunBaseline(Options{Cwd: project, Argv: args, PackageRoot: packageRoot,
		Getenv: modeEnvironment(t.TempDir())})
	if err != nil {
		failure, ok := errors.AsType[*lwconfig.Error](err)
		if !ok {
			t.Fatal(err)
		}
		return &Result{Stdout: result.Stdout, Stderr: result.Stderr + failure.Stderr(), Code: lwconfig.InvalidInputCode}
	}
	return result
}

func writeBaselineOf(t *testing.T, project string) {
	t.Helper()
	if result := runMode(t, project, []string{"--only", "rel", "--include-contextual", "--write-baseline"}); result.Code != 0 {
		t.Fatalf("write-baseline: %s", result.Stderr)
	}
}

func baselineText(t *testing.T, project string) string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(project, defaultBaselineFileName))
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}

func recordedCount(t *testing.T, project string) int {
	t.Helper()
	var document struct {
		Pillars map[string]struct{ Findings []struct{ Count int } }
	}
	if err := json.Unmarshal([]byte(baselineText(t, project)), &document); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, section := range document.Pillars {
		for _, entry := range section.Findings {
			total += entry.Count
		}
	}
	return total
}

// reliabilityAgainstBaseline are the reliability findings the baseline does not hide, and its stale count.
func reliabilityAgainstBaseline(t *testing.T, project string) (files []string, stale int) {
	t.Helper()
	result := runMode(t, project, []string{"--only", "rel", "--include-contextual", "--baseline", "--json"})
	var report struct {
		Reliability struct {
			BaselineStale int
			Findings      []struct{ File string }
		}
	}
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v: %s %s", err, result.Stdout, result.Stderr)
	}
	for _, finding := range report.Reliability.Findings {
		files = append(files, filepath.Base(finding.File))
	}
	slices.Sort(files)
	return files, report.Reliability.BaselineStale
}

func writeSource(t *testing.T, project, name, contents string) {
	t.Helper()
	file := filepath.Join(project, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantsOutput(t *testing.T, result *Result, code int, wanted string) {
	t.Helper()
	if result.Code != code || !strings.Contains(result.Stdout+result.Stderr, wanted) {
		t.Fatalf("exit %d, want %d with %q:\n%s%s", result.Code, code, wanted, result.Stdout, result.Stderr)
	}
}

func TestBaselinePruneRemovesOnlyStaleEntries(t *testing.T) {
	project := writeProject(t, map[string]string{"tsconfig.json": pruneTsconfig, "one.ts": swallowing("one"), "two.ts": swallowing("two")})
	writeBaselineOf(t, project)
	writeSource(t, project, "two.ts", "export const two = 2;\n")
	before := baselineText(t, project)
	wantsOutput(t, runPrune(t, project, "prune", "--dry-run", "--only", "rel"), 0, "Would remove 1 stale baseline finding (1 entry)")
	if baselineText(t, project) != before {
		t.Fatal("--dry-run changed the baseline")
	}
	wantsOutput(t, runPrune(t, project, "prune", "--only", "rel"), 0, "Removed 1 stale baseline finding (1 entry)")
	if files, stale := reliabilityAgainstBaseline(t, project); len(files) != 0 || stale != 0 {
		t.Fatalf("after pruning: %v, %d stale", files, stale)
	}
	wantsOutput(t, runPrune(t, project, "prune", "--only", "rel"), 0, "No stale entries")
}

func TestBaselinePruneLowersACount(t *testing.T) {
	copies := func(names ...string) string {
		var text []string
		for _, name := range names {
			text = append(text, swallowing(name))
		}
		return strings.Join(text, "\n")
	}
	project := writeProject(t, map[string]string{"tsconfig.json": pruneTsconfig, "index.ts": copies("a", "b", "c")})
	writeBaselineOf(t, project)
	if count := recordedCount(t, project); count != 3 {
		t.Fatalf("recorded %d", count)
	}
	writeSource(t, project, "index.ts", copies("a", "b"))
	wantsOutput(t, runPrune(t, project, "prune", "--only", "rel"), 0, "Removed 1")
	if count := recordedCount(t, project); count != 2 {
		t.Fatalf("kept %d", count)
	}
}

func TestBaselinePruneKeepsContextMatches(t *testing.T) {
	project := writeProject(t, map[string]string{"tsconfig.json": pruneTsconfig, "one.ts": swallowing("one"), "two.ts": swallowing("two")})
	writeBaselineOf(t, project)
	writeSource(t, project, "one.ts", "export function one(text: string) {\n  try {\n    return JSON.parse(text);\n  } catch {}\n}\n")
	writeSource(t, project, "two.ts", "export const two = 2;\n")
	wantsOutput(t, runPrune(t, project, "prune", "--only", "rel"), 0, "Removed 1 stale baseline finding (1 entry)")
	if files, _ := reliabilityAgainstBaseline(t, project); recordedCount(t, project) != 1 || len(files) != 0 {
		t.Fatalf("new: %v", files)
	}
}

func TestBaselinePruneRefusals(t *testing.T) {
	project := writeProject(t, map[string]string{"tsconfig.json": pruneTsconfig, "one.ts": swallowing("one")})
	missing := runPrune(t, project, "prune", "--only", "rel,maint")
	wantsOutput(t, missing, 2, "Baseline not found")
	if strings.Count(missing.Stderr, "Baseline not found:") != 1 {
		t.Fatalf("named twice: %s", missing.Stderr)
	}
	wantsOutput(t, runPrune(t, project, "prune", "--min-impact=high"), 2, "needs a full scan")
	wantsOutput(t, runPrune(t, project, "frobnicate"), 2, "Unknown baseline command")
	writeBaselineOf(t, project)
	before := baselineText(t, project)
	writeSource(t, project, "broken.ts", "export const = ;\n")
	refused := runPrune(t, project, "prune", "--only", "rel")
	if refused.Code != 2 || !strings.Contains(refused.Stderr, "scan did not complete") && !strings.Contains(refused.Stderr, "skipped") {
		t.Fatalf("exit %d: %s", refused.Code, refused.Stderr)
	}
	if baselineText(t, project) != before {
		t.Fatal("a refused prune wrote the baseline")
	}
}

func TestBaselinePruneOfOneFolderKeepsItsSiblings(t *testing.T) {
	project := writeProject(t, map[string]string{
		"tsconfig.json":   `{"compilerOptions":{"strict":true},"include":["**/*.ts"]}`,
		"a/tsconfig.json": pruneTsconfig, "a/index.ts": swallowing("a"),
		"b/tsconfig.json": pruneTsconfig, "b/index.ts": swallowing("b"),
	})
	writeBaselineOf(t, project)
	writeSource(t, project, "a/index.ts", "export const a = 1;\n")
	wantsOutput(t, runPrune(t, project, "prune", "a", "--baseline", "loadwise-baseline.json", "--only", "rel"), 0, "Removed 1 stale baseline finding")
	if count := recordedCount(t, project); count != 1 {
		t.Fatalf("kept %d", count)
	}
}

func TestBaselinePruneRefusesAnUncheckedWorkspace(t *testing.T) {
	empty := `{"version":1,"pillars":{"reliability":{"findings":[]}}}`
	project := writeProject(t, map[string]string{
		"package.json":                      `{"workspaces":["packages/*"]}`,
		"packages/typed/package.json":       `{"name":"typed"}`,
		"packages/typed/tsconfig.json":      pruneTsconfig,
		"packages/typed/index.ts":           swallowing("typed"),
		"packages/nested/package.json":      `{"name":"nested"}`,
		"packages/nested/src/tsconfig.json": pruneTsconfig,
		"packages/nested/src/index.ts":      swallowing("nested"),
		defaultBaselineFileName:             empty,
	})
	wantsOutput(t, runPrune(t, project, "prune", "--only", "rel"), 2, "missing a source config: nested")
	if baselineText(t, project) != empty {
		t.Fatal("a refused prune wrote the baseline")
	}
}

func TestPruneFlagsStopAtTheSeparator(t *testing.T) {
	parsed, err := parsePruneArguments([]string{"--baseline", "custom.json", "--", "--dry-run", "--help", "--baseline=other.json"})
	if err != nil || parsed.dryRun || parsed.help || parsed.file == nil || *parsed.file != "custom.json" ||
		!slices.Equal(parsed.scanArgs, []string{"--", "--dry-run", "--help", "--baseline=other.json"}) {
		t.Fatalf("%+v, %v", parsed, err)
	}
}

func TestBaselinePruneScansAFolderNamedLikeAFlag(t *testing.T) {
	project := writeProject(t, map[string]string{
		"tsconfig.json": pruneTsconfig, "parent.ts": "export const = ;\n",
		"--json/tsconfig.json": pruneTsconfig, "--json/index.ts": swallowing("child"),
	})
	child := filepath.Join(project, "--json")
	writeBaselineOf(t, child)
	if count := recordedCount(t, child); count != 1 {
		t.Fatalf("recorded %d", count)
	}
	wantsOutput(t, runPrune(t, project, "prune", "--dry-run", "--only", "rel", "--", "--json"), 0, "No stale entries")
}

func TestPruneRefusesACheckerThatFailed(t *testing.T) {
	for code, refused := range map[int]bool{0: false, thresholdMetCode: false, 2: true} {
		runs := []checkerRun{{Checker: "rel", Code: code, Stdout: `{"findings":[]}`}}
		_, err := pruneReports([]string{"rel"}, runs)
		if (err != nil) != refused {
			t.Errorf("exit %d: %v", code, err)
		}
	}
}
