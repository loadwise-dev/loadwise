package checkrun

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// renamedBaselineSource is long enough for Git to still see a rename after a few added lines.
func renamedBaselineSource(name string) string {
	return swallowing(name) + "export const " + name + "Settings = {\n  first: 1,\n  second: 2,\n  third: 3,\n  fourth: 4,\n  fifth: 5,\n};\n"
}

func gitIn(t *testing.T, project string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", project, "-c", "core.autocrlf=false", "-c", "core.hooksPath=",
		"-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, output)
	}
}

// baselinedProject records a baseline of one finding each in one.ts and two.ts, and commits it all.
func baselinedProject(t *testing.T, withGit bool) string {
	t.Helper()
	project := writeProject(t, map[string]string{
		"tsconfig.json": `{"compilerOptions":{"strict":true},"include":["**/*.ts"]}`,
		"one.ts":        renamedBaselineSource("one"),
		"two.ts":        renamedBaselineSource("two"),
	})
	writeBaselineOf(t, project)
	if withGit {
		gitIn(t, project, "init", "-q")
		gitIn(t, project, "add", "-A")
		gitIn(t, project, "commit", "-q", "-m", "base")
	}
	return project
}

func move(t *testing.T, project, from, to string) {
	t.Helper()
	target := filepath.Join(project, filepath.FromSlash(to))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(project, filepath.FromSlash(from)), target); err != nil {
		t.Fatal(err)
	}
}

func wantsNew(t *testing.T, step, project string, stale int, files ...string) {
	t.Helper()
	found, foundStale := reliabilityAgainstBaseline(t, project)
	if !slices.Equal(found, files) || foundStale != stale {
		t.Errorf("%s: new %v (%d stale), want %v (%d stale)", step, found, foundStale, files, stale)
	}
}

func TestBaselineFollowsGitRenames(t *testing.T) {
	project := baselinedProject(t, true)
	move(t, project, "one.ts", "moved/uno.ts")
	gitIn(t, project, "add", "-A")
	wantsNew(t, "staged rename", project, 0)
	gitIn(t, project, "commit", "-q", "-m", "rename")
	wantsNew(t, "committed rename", project, 0)
	writeSource(t, project, "moved/uno.ts", "export const added = 0;\n"+renamedBaselineSource("one"))
	wantsNew(t, "rename and unrelated edit", project, 0)
	writeSource(t, project, "moved/uno.ts", renamedBaselineSource("one")+swallowing("another"))
	wantsNew(t, "rename and a new finding", project, 0, "uno.ts")
}

func TestBaselineReportsACopy(t *testing.T) {
	project := baselinedProject(t, true)
	writeSource(t, project, "copy.ts", renamedBaselineSource("one"))
	gitIn(t, project, "add", "-A")
	wantsNew(t, "copy", project, 0, "copy.ts")
	// Of a copy and a rename of the same file, one entry hides only the renamed one.
	move(t, project, "one.ts", "uno.ts")
	gitIn(t, project, "add", "-A")
	found, _ := reliabilityAgainstBaseline(t, project)
	if len(found) != 1 {
		t.Errorf("copy and rename: %v", found)
	}
}

func TestBaselineKeepsSwappedFilesApart(t *testing.T) {
	project := baselinedProject(t, true)
	move(t, project, "one.ts", "held.ts")
	move(t, project, "two.ts", "one.ts")
	move(t, project, "held.ts", "two.ts")
	gitIn(t, project, "add", "-A")
	// Both paths still exist, so Git reports no rename and each path is judged by its own entry, as without the rule. The
	// flagged rows are the same text, so each entry accounts for one finding and no more.
	wantsNew(t, "swapped", project, 0)
	writeSource(t, project, "one.ts", renamedBaselineSource("two")+swallowing("another"))
	wantsNew(t, "swapped with a new finding", project, 0, "one.ts")
}

func TestBaselineWithoutGitFollowsNoRename(t *testing.T) {
	project := baselinedProject(t, false)
	move(t, project, "one.ts", "uno.ts")
	wantsNew(t, "no git", project, 1, "uno.ts")
}

func TestBaselinePruneKeepsRenamedEntries(t *testing.T) {
	project := baselinedProject(t, true)
	move(t, project, "one.ts", "uno.ts")
	gitIn(t, project, "add", "-A")
	before := baselineText(t, project)
	wantsOutput(t, runPrune(t, project, "prune", "--only", "rel"), 0, "No stale entries")
	if baselineText(t, project) != before {
		t.Fatal("a prune with nothing stale changed the baseline")
	}
	writeSource(t, project, "two.ts", "export const two = 2;\n")
	wantsOutput(t, runPrune(t, project, "prune", "--only", "rel"), 0, "Removed 1 stale baseline finding (1 entry)")
	if count := recordedCount(t, project); count != 1 {
		t.Fatalf("kept %d", count)
	}
	gitIn(t, project, "add", "-A")
	gitIn(t, project, "commit", "-q", "-m", "pruned")
	wantsNew(t, "after committing the pruned baseline", project, 0)
}
