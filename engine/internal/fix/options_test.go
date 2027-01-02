package fix

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

func parsedCommand(t *testing.T, cwd string, terminal bool, args ...string) (*command, error) {
	t.Helper()
	parsed, err := lwconfig.ParseArgs(args, commandOptions)
	if err != nil {
		t.Fatal(err)
	}
	return newCommand(args, values{parsed}, cwd, terminal)
}

func TestCommandLines(t *testing.T) {
	cwd := t.TempDir()
	for _, folder := range []string{"perf", "app", "--include-contextual"} {
		if err := os.Mkdir(filepath.Join(cwd, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(t, "", cwd, "file.ts")
	hash := strings.Repeat("a", 64)
	for line, wanted := range map[string]string{
		"1":                           `Invalid checker "1"`,
		"perf,,sec":                   `Invalid checker ""`,
		"perf spelling-error":         `Invalid checker "spelling-error"`,
		"./missing":                   `Project directory "./missing" does not exist.`,
		"./file.ts":                   `Project directory "./file.ts" is not a directory.`,
		"app ./perf":                  "at most one project directory",
		"--rule=":                     "nonempty rule ID",
		"--rule nope":                 `Unknown Loadwise rule "nope"`,
		"--id=":                       "nonempty finding ID",
		"--handoff --apply":           "--handoff is read-only",
		"--handoff --json":            "--handoff prints Markdown",
		"--handoff --id x":            "--id cannot be combined with --handoff",
		"--patch --apply":             "--patch is read-only",
		"--review":                    "--review saves an applied fix report",
		"--review --apply --dry-run":  "--review saves an applied fix report",
		"--record-reversal":           "--record-reversal requires an applied run",
		"--recipe x":                  "--recipe needs --all",
		"--polyglot-preview x --id a": "SHA-256",
		"--polyglot-preview " + hash:  "one finding --id",
		"--polyglot-preview " + hash + " --id a,b":          "one finding --id",
		"--polyglot-preview " + hash + " --id a --all":      "is read-only",
		"--polyglot-preview " + hash + " --id a --only sec": "only supports the maintainability checker",
	} {
		if _, err := parsedCommand(t, cwd, false, strings.Fields(line)...); err == nil || !strings.Contains(err.Error(), wanted) {
			t.Errorf("%s: %v", line, err)
		}
	}
	if _, err := parsedCommand(t, cwd, true, "--patch"); err == nil || !strings.Contains(err.Error(), "redirect stdout") {
		t.Errorf("a patch on a terminal: %v", err)
	}
	for line, sample := range map[string]struct {
		selected string
		dryRun   bool
		approval Approval
		command  string
	}{
		"":                              {"", true, ApprovedAutomatic, "npx loadwise fix --apply"},
		"--yes performance security":    {"perf,sec", false, ApprovedAutomatic, "npx loadwise fix --apply performance security"},
		"--all --dry-run":               {"", true, ApprovedReview, "npx loadwise fix --all"},
		"--apply --unsafe-fixes":        {"", false, ApprovedReview, "npx loadwise fix --apply --unsafe-fixes"},
		"--id a,b":                      {"", false, ApprovedEach, "npx loadwise fix --id a,b"},
		"./perf --only rel,rel":         {"rel", true, ApprovedAutomatic, "npx loadwise fix --apply ./perf --only rel,rel"},
		"--include-contextual --staged": {"", true, ApprovedAutomatic, "npx loadwise fix --apply --all-findings --staged"},
		"-- --include-contextual":       {"", true, ApprovedAutomatic, "npx loadwise fix --apply -- --include-contextual"},
		"--dry-run -- perf":             {"perf", true, ApprovedAutomatic, "npx loadwise fix --apply -- perf"},
	} {
		c, err := parsedCommand(t, cwd, false, strings.Fields(line)...)
		if err != nil {
			t.Errorf("%s: %v", line, err)
			continue
		}
		if strings.Join(c.selected, ",") != sample.selected || c.dryRun != sample.dryRun || c.approval != sample.approval || strings.ReplaceAll(c.applyCommand, "'", "") != sample.command {
			t.Errorf("%s: %+v", line, c)
		}
	}
}

func TestHandoff(t *testing.T) {
	c, err := parsedCommand(t, t.TempDir(), false, "--handoff", "sec", "--workspace", "app one", "--changed-since", "main", "--all-findings")
	if err != nil {
		t.Fatal(err)
	}
	site := func(id string, line int) *jsv.Object {
		finding := manualFinding(id, "rule-a", "a.ts", line)
		finding.Set("checker", "sec")
		finding.Set("message", "Inspect `this`.")
		return finding
	}
	related := site("a2", 9)
	related.Set("contextualReason", "test source")
	related.Set("related", []any{jsv.NewObject(jsv.Member{Key: "file", Value: "b.ts"}, jsv.Member{Key: "line", Value: 3.0})})
	brief := c.handoffText([]*jsv.Object{site("a1", 1), fixOf("fixed", replace("a.ts", 1, "a", "b")), related})
	for _, wanted := range []string{"2 findings have no generated edit", "## sec / rule-a\n\n    \"Inspect `this`.\"\n    #a1 \"a.ts:1", "    #a2 \"a.ts:9",
		"lower confidence: \"test source\"", "related: \"b.ts:3\"", "`loadwise check --only sec ", "--changed-since", "--all-findings --json`"} {
		if !strings.Contains(brief, wanted) {
			t.Errorf("no %q in\n%s", wanted, brief)
		}
	}
	if strings.Count(brief, "Inspect `this`.") != 1 || strings.Contains(brief, "fixed") {
		t.Errorf("brief\n%s", brief)
	}
	if empty := c.handoffText(nil); !strings.HasSuffix(empty, "No manual findings in the selected checkers.") {
		t.Errorf("empty brief %q", empty)
	}
}

// The patch, applied by Git to the untouched files, gives exactly what applying the fixes gives.
func TestPatchAndReversal(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	state := t.TempDir()
	for _, name := range []string{"LOCALAPPDATA", "XDG_STATE_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(name, state)
	}
	t.Setenv("GIT_DIR", filepath.Join(state, "elsewhere"))
	files := map[string]string{"package.json": "{}", "with space.ts": "\ufeffexport const a = 1;\r\nexport const b = 1;", "b.ts": "export const c = 1;\n"}
	findings := func() []*jsv.Object {
		return []*jsv.Object{fixOf("1", replace("with space.ts", 2, "export const b = 1;", "export const b = 2;")),
			fixOf("2", replace("b.ts", 1, "export const c = 1;", "export const c = 2;"), edit.Change{File: "new/deep.ts", Line: 1, After: "export const d = 1;", Create: true})}
	}
	root := project(t, files)
	preview, err := Preview(findings(), Options{Directory: root, Approval: ApprovedEach})
	if err != nil {
		t.Fatal(err)
	}
	patch, err := Patch(preview.Updates, root)
	if err != nil {
		t.Fatal(err)
	}
	patched := project(t, files)
	apply := exec.Command(git, "-c", "core.autocrlf=false", "apply", "--whitespace=nowarn", "-")
	apply.Dir, apply.Stdin, apply.Env = patched, strings.NewReader(patch), patchEnvironment()
	if output, err := apply.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v\n%s\n%s", err, output, patch)
	}

	var stdout, stderr bytes.Buffer
	session := &Session{Cwd: root, Stdout: &stdout, Stderr: &stderr}
	if code, err := session.fix(&command{scope: Scope{Directory: root}, approval: ApprovedEach, json: true, recordReversal: true}, Selection{Findings: findings(), ByID: true}, false); code != 0 || err != nil {
		t.Fatal(code, err, stderr.String())
	}
	for _, name := range []string{"with space.ts", "b.ts", "new/deep.ts"} {
		if textOf(t, root, name) != textOf(t, patched, name) || textOf(t, root, name) == files[name] {
			t.Errorf("%s: applied %q, patched %q", name, textOf(t, root, name), textOf(t, patched, name))
		}
	}
	id := regexp.MustCompile(`"reversalId":"([^"]+)"`).FindStringSubmatch(stdout.String())
	if id == nil {
		t.Fatal(stdout.String())
	}
	for _, args := range [][]string{{"--reverse", id[1], "--all"}, {"--reverse", id[1], "--apply", "--dry-run"}, {"--reverse", "00000000-0000-4000-8000-000000000000"}} {
		if _, err := Run(session, args); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if _, err := Run(session, []string{"--reverse", id[1]}); err != nil || textOf(t, root, "b.ts") == files["b.ts"] {
		t.Errorf("the reversal preview wrote, or failed: %v", err)
	}
	if _, err := Run(session, []string{"--reverse", id[1], "--apply"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"with space.ts", "b.ts"} {
		if textOf(t, root, name) != files[name] {
			t.Errorf("%s was not restored: %q", name, textOf(t, root, name))
		}
	}
	if _, err := os.Stat(filepath.Join(root, "new", "deep.ts")); !os.IsNotExist(err) {
		t.Errorf("the new file stayed: %v", err)
	}
	if _, err := Run(session, []string{"--reverse", id[1], "--apply"}); err == nil {
		t.Error("a run was reversed twice")
	}
}

func TestPatchStaysInsideTheProject(t *testing.T) {
	text := "x"
	if _, err := Patch([]fixwrite.Edit{{File: filepath.Join(t.TempDir(), "outside.ts"), After: &text}}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "outside the selected project") {
		t.Error(err)
	}
}
