package tui

// The fix route of the screens over real scans: what a check shows is applied by a whole run of `loadwise fix`.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/fix"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const (
	sampleIndex = "import { used } from './lib';\nimport { readFile, writeFile, rm } from 'node:fs/promises';\n\n" +
		"export const run = () => [used, rm];\n"
	fixedIndex = "import { rm } from 'node:fs/promises';"
	sampleLib  = "export const used = 1;\n"
	sampleForm = "export function Save() {\n  return (\n    <form>\n" +
		"      <button onClick={() => undefined}>Save</button>\n    </form>\n  );\n}\n"
	cleanIndex  = "import { used } from './lib';\n\nexport const run = () => [used];\n"
	importRule  = "unused-import"
	buttonRule  = "a11y-button-missing-type"
	fixedButton = `<button type="button"`
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func sampleProject() map[string]string {
	return map[string]string{
		"package.json":  `{"name":"probe","version":"1.0.0","main":"src/index.ts","dependencies":{"react":"19.0.0"}}`,
		"tsconfig.json": `{"compilerOptions":{"strict":true,"jsx":"react-jsx"},"include":["src"]}`,
		"src/index.ts":  sampleIndex,
		"src/lib.ts":    sampleLib,
		"src/save.tsx":  sampleForm,
	}
}

// isolate keeps a run away from the user's own settings.
func isolate(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(name, home)
	}
	t.Setenv("LOADWISE_NO_CACHE", "1")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func readSource(t *testing.T, root, file string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// shownFindings are what the screens show after a check of the project.
func shownFindings(t *testing.T, project ProjectOptions, arguments ...string) []*Finding {
	t.Helper()
	argv := slices.Concat([]string{"check", "--json"}, arguments)
	result, err := checkrun.Run(checkrun.Options{Cwd: project.Directory, Argv: argv, Getenv: os.Getenv})
	if err != nil {
		t.Fatal(err)
	}
	report, err := ParseReport(result.Stdout, project.Directory, project.Directory)
	if err != nil {
		t.Fatal(err, result.Stderr)
	}
	showTogether(report, runFixer{cwd: project.Directory, project: project}.previewTogether(report.Findings))
	return report.Findings
}

func ofRule(t *testing.T, findings []*Finding, rule string, count int) []*Finding {
	t.Helper()
	found := []*Finding{}
	for _, finding := range findings {
		if finding.RuleID == rule && finding.FixSafety != safetyNone {
			found = append(found, finding)
		}
	}
	if len(found) != count {
		t.Fatalf("%d fixable %s, want %d", len(found), rule, count)
	}
	return found
}

type applied struct {
	ids    int
	reason string
}

func runBatch(t *testing.T, project ProjectOptions, targets []*Finding, safeOnly bool) applied {
	t.Helper()
	batch := fixBatches(targets)[0]
	previews := map[string]together{}
	for _, target := range targets {
		if target.together != nil {
			previews[target.ID] = *target.together
		}
	}
	result := runFixer{cwd: project.Directory, project: project}.Start(FixRequest{Checker: batch.checker,
		IDs: batch.ids, Findings: approved(targets, batch), Together: previews, SafeOnly: safeOnly}).Wait()
	fixed, reason := readFixResult(result.Stdout, batch.ids)
	if reason == "" {
		reason = firstLine(result.Stderr)
	}
	if _, set := os.LookupEnv(safeOnlyVariable); set {
		t.Error("the safe-only rule stayed in the environment")
	}
	return applied{len(fixed), reason}
}

func newSample(t *testing.T) ProjectOptions {
	t.Helper()
	isolate(t)
	root := t.TempDir()
	writeFiles(t, root, sampleProject())
	return ProjectOptions{Directory: root}
}

func TestRunFixerAppliesWhatWasShown(t *testing.T) {
	project := newSample(t)
	findings := shownFindings(t, project)
	// Two removals from one import list become one edit, which is still exactly what was shown.
	if got := runBatch(t, project, ofRule(t, findings, importRule, 2), true); got.ids != 2 {
		t.Fatal(got)
	}
	if source := readSource(t, project.Directory, "src/index.ts"); !strings.Contains(source, fixedIndex) {
		t.Fatal(source)
	}
	button := ofRule(t, findings, buttonRule, 1)
	if got := runBatch(t, project, button, true); got.ids != 0 || got.reason != staleSelection {
		t.Error("an unsafe fix passed the safe-only rule", got)
	}
	if source := readSource(t, project.Directory, "src/save.tsx"); source != sampleForm {
		t.Error(source)
	}
	if got := runBatch(t, project, button, false); got.ids != 1 {
		t.Fatal(got)
	}
	if source := readSource(t, project.Directory, "src/save.tsx"); !strings.Contains(source, fixedButton) {
		t.Error(source)
	}
}

func TestFailedFixResultKeepsNamedRefusalReport(t *testing.T) {
	const report = `{"changedFiles":0,"applied":[],"notApplied":[{"id":"blocked","reason":"Overlapping edits."}]}`
	failure := lwconfig.NewUsageError("Selected fixes could not all be applied. No files changed.")
	result := failedFixResult(failure, report)
	if result.Code != lwconfig.InvalidInputCode || result.Stderr != failure.Stderr() || result.Stdout != report {
		t.Fatalf("lost refusal output: %+v", result)
	}
	if fixed, reason := readFixResult(result.Stdout, []string{"blocked"}); len(fixed) != 0 || reason != "Overlapping edits." {
		t.Fatalf("fixed %v, reason %q", fixed, reason)
	}
}

func TestRunFixerRefusesWhatWasNotShown(t *testing.T) {
	for name, change := range map[string]struct{ old, new string }{
		"the line changed": {"writeFile, rm }", "writeFile, rm, stat }"},
		"the line moved":   {"import { used }", "// moved\nimport { used }"},
		"the name is used": {"[used, rm]", "[used, rm, readFile]"},
	} {
		t.Run(name, func(t *testing.T) {
			project := newSample(t)
			findings := ofRule(t, shownFindings(t, project), importRule, 2)
			edited := strings.Replace(sampleIndex, change.old, change.new, 1)
			writeFiles(t, project.Directory, map[string]string{"src/index.ts": edited})
			got := runBatch(t, project, findings, true)
			if got.ids != 0 || got.reason == "" || readSource(t, project.Directory, "src/index.ts") != edited {
				t.Error(got, readSource(t, project.Directory, "src/index.ts"))
			}
			t.Log(got.reason)
		})
	}
}

func TestRunFixerLeavesAReadOnlyFile(t *testing.T) {
	project := newSample(t)
	findings := ofRule(t, shownFindings(t, project), importRule, 2)
	source := filepath.Join(project.Directory, "src", "index.ts")
	if err := os.Chmod(source, 0o400); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(source, 0o600) }()
	got := runBatch(t, project, findings, true)
	if got.ids != 0 || !strings.Contains(got.reason, "Cannot write") || readSource(t, project.Directory, "src/index.ts") != sampleIndex {
		t.Error(got)
	}
	entries, err := os.ReadDir(filepath.Dir(source))
	if err != nil || len(entries) != 3 {
		t.Error("staged copies stayed", entries, err)
	}
}

func TestRunFixerStoppedBeforeTheWrite(t *testing.T) {
	project := newSample(t)
	findings := ofRule(t, shownFindings(t, project), importRule, 2)
	batch := fixBatches(findings)[0]
	process := runFixer{cwd: project.Directory, project: project}.Start(FixRequest{Checker: batch.checker,
		IDs: batch.ids, Findings: approved(findings, batch), SafeOnly: true})
	process.Stop()
	result := process.Wait()
	if result.Code == 0 || !strings.Contains(result.Stderr, errStopped.Error()) ||
		readSource(t, project.Directory, "src/index.ts") != sampleIndex {
		t.Error(result)
	}
	running := &runProcess{}
	if err := running.startWriting(); err != nil || !running.isWriting() {
		t.Error(err)
	}
	stopped := &runProcess{}
	stopped.Stop()
	if err := stopped.startWriting(); err == nil || stopped.isWriting() {
		t.Error("a stopped run may not start writing")
	}
}

func git(t *testing.T, root string, arguments ...string) {
	t.Helper()
	command := exec.Command("git", slices.Concat([]string{"-C", root, "-c", "user.name=test", "-c",
		"user.email=test@example.invalid", "-c", "core.autocrlf=false"}, arguments)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", arguments, err, output)
	}
}

// committed is a repository whose first commit has the project without its unused imports.
func committed(t *testing.T) ProjectOptions {
	t.Helper()
	project := newSample(t)
	writeFiles(t, project.Directory, map[string]string{"src/index.ts": cleanIndex})
	git(t, project.Directory, "init", "-q")
	git(t, project.Directory, "add", ".")
	git(t, project.Directory, "commit", "-q", "-m", "first")
	writeFiles(t, project.Directory, map[string]string{"src/index.ts": sampleIndex})
	return project
}

func TestRunFixerHoldsTheScopeOfTheCheck(t *testing.T) {
	since := "HEAD~1"
	for name, scope := range map[string]struct {
		arguments []string
		values    func(*ProjectOptions)
		prepare   func(*testing.T, string)
	}{
		"staged": {[]string{"--staged"}, func(p *ProjectOptions) { p.Values.Staged = true },
			func(t *testing.T, root string) { git(t, root, "add", "src/index.ts") }},
		"uncommitted": {[]string{"--uncommitted"}, func(p *ProjectOptions) { p.Values.Uncommitted = true },
			func(*testing.T, string) {}},
		"changed since": {[]string{"--changed-since", since}, func(p *ProjectOptions) { p.Values.ChangedSince = &since },
			func(t *testing.T, root string) { git(t, root, "commit", "-q", "-a", "-m", "second") }},
	} {
		t.Run(name, func(t *testing.T) {
			project := committed(t)
			scope.prepare(t, project.Directory)
			scope.values(&project)
			findings := shownFindings(t, project, scope.arguments...)
			if slices.ContainsFunc(findings, func(finding *Finding) bool { return finding.RuleID == buttonRule }) {
				t.Fatal("the check shows an unchanged file")
			}
			if got := runBatch(t, project, ofRule(t, findings, importRule, 2), true); got.ids != 2 {
				t.Fatal(got)
			}
			if source := readSource(t, project.Directory, "src/index.ts"); !strings.Contains(source, fixedIndex) {
				t.Fatal(source)
			}
		})
	}
	t.Run("staged file with unstaged edits", func(t *testing.T) {
		project := committed(t)
		git(t, project.Directory, "add", "src/index.ts")
		project.Values.Staged = true
		findings := ofRule(t, shownFindings(t, project, "--staged"), importRule, 2)
		edited := sampleIndex + "export const later = 2;\n"
		writeFiles(t, project.Directory, map[string]string{"src/index.ts": edited})
		if got := runBatch(t, project, findings, true); got.ids != 0 || got.reason == "" ||
			readSource(t, project.Directory, "src/index.ts") != edited {
			t.Error(got)
		}
	})
}

func TestRunFixerHoldsTheWorkspace(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	files := map[string]string{"package.json": `{"name":"root","private":true,"workspaces":["packages/*"]}`}
	for _, workspace := range []string{"first", "second"} {
		for name, content := range sampleProject() {
			files["packages/"+workspace+"/"+name] = strings.Replace(content, `"probe"`, `"`+workspace+`"`, 1)
		}
	}
	writeFiles(t, root, files)
	project := ProjectOptions{Directory: root}
	project.Values.Workspace = []string{"second"}
	findings := ofRule(t, shownFindings(t, project, "--workspace", "second"), importRule, 2)
	if got := runBatch(t, project, findings, true); got.ids != 2 {
		t.Fatal(got)
	}
	if readSource(t, root, "packages/first/src/index.ts") != sampleIndex ||
		!strings.Contains(readSource(t, root, "packages/second/src/index.ts"), fixedIndex) {
		t.Error("the wrong workspace was written")
	}
}

func TestLeavingWaitsForAWriteThatHasBegun(t *testing.T) {
	for _, writing := range []bool{false, true} {
		run := &runProcess{done: make(chan struct{}), writing: writing}
		left := make(chan struct{})
		go func() {
			(&controller{stopping: run}).awaitStopped()
			close(left)
		}()
		if writing {
			select {
			case <-left:
				t.Fatal("left during a write")
			case <-time.After(200 * time.Millisecond):
			}
			close(run.done)
		}
		select {
		case <-left:
		case <-time.After(10 * time.Second):
			t.Fatal("did not leave, writing:", writing)
		}
	}
}

// commandFix applies the same fixes through `loadwise fix` to a second copy of the project.
func commandFix(t *testing.T, project map[string]string, ids ...string) string {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, project)
	var stdout, stderr strings.Builder
	session := fix.NewSession(root, "", "")
	session.Stdin, session.StdinTTY, session.StdoutTTY = nil, false, false
	session.Stdout, session.Stderr = &stdout, &stderr
	if code, err := fix.Run(session, []string{root, "--id", strings.Join(ids, ","), "--json"}); err != nil || code != 0 {
		t.Fatal(code, err, stderr.String())
	}
	return root
}

func TestScreensWriteTheSameFilesAsTheFixCommand(t *testing.T) {
	lone := sampleProject()
	lone["src/index.ts"] = "import { used } from './lib';\nimport { readFile, rm } from 'node:fs/promises';\n\n" +
		"export const run = () => [used, rm];\n"
	for name, item := range map[string]struct {
		project   map[string]string
		rule      string
		count     int
		single    bool
		file      string
		commented bool
	}{
		"both removals of a statement": {sampleProject(), importRule, 2, false, "src/index.ts", true},
		"one of the two":               {sampleProject(), importRule, 2, true, "src/index.ts", false},
		"a lone removal":               {lone, importRule, 1, false, "src/index.ts", true},
		"a fix that needs review":      {sampleProject(), buttonRule, 1, true, "src/save.tsx", true},
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			root := t.TempDir()
			writeFiles(t, root, item.project)
			project := ProjectOptions{Directory: root}
			targets := ofRule(t, shownFindings(t, project), item.rule, item.count)
			if item.single {
				targets = targets[:1]
			}
			ids := []string{}
			for _, target := range targets {
				ids = append(ids, target.ID)
			}
			if apply := runBatch(t, project, targets, item.rule == importRule); apply.ids != len(ids) {
				t.Fatal(apply)
			}
			written := readSource(t, root, item.file)
			if other := readSource(t, commandFix(t, item.project, ids...), item.file); written != other {
				t.Fatalf("screens wrote\n%s\nthe fix command wrote\n%s", written, other)
			}
			// Every written comment line was in the preview.
			if strings.Contains(written, "// Loadwise "+item.rule) != item.commented {
				t.Fatalf("comment: %s", written)
			}
			for line := range strings.SplitSeq(written, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") &&
					!strings.Contains(targets[0].FixDiff, strings.TrimSpace(line)) {
					t.Fatalf("%q was not shown: %s", line, targets[0].FixDiff)
				}
			}
		})
	}
}

func TestPrintedLinesAreKeptForTheScreens(t *testing.T) {
	log := &noteLog{}
	original := os.Stderr
	restore, err := captureOutput(log)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(os.Stderr, "a stray \x1b[2J warning")
	fmt.Println("printed")
	restore()
	restore()
	if os.Stderr != original {
		t.Fatal("standard error was not put back")
	}
	all := log.all()
	if !strings.Contains(all, "warning") || !strings.Contains(all, "printed") || strings.Contains(all, "\x1b") {
		t.Fatalf("%q", all)
	}
	v := newView(t, performance(testFinding("a", "first", "safe")), options{})
	v.c.notes = &noteLog{}
	v.c.notes.add("Note: the formatter failed.\n")
	v.keys("F")
	v.finishFix(object_{"applied": []any{"a"}})
	v.expect("Applied 1 safe fix. Note: the formatter failed.")
	if v.c.notes.fresh() != "" {
		t.Error("shown twice")
	}
}
