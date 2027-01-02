package fix

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

func gitIn(t *testing.T, root string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "core.autocrlf=false", "-c", "commit.gpgsign=false"}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

// The first line of both files is staged and the second is not changed. b.ts also has an edit that is not staged.
func TestChangedLineScopes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := project(t, map[string]string{"a.ts": "old\nsecond\n", "b.ts": "old\nsecond\nthird\n"})
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "base")
	put(t, "first\nsecond\n", root, "a.ts")
	put(t, "first\nsecond\nthird\n", root, "b.ts")
	gitIn(t, root, "add", "-A")
	put(t, "first\nsecond\nthird, edited\n", root, "b.ts")
	index := filepath.Join(root, ".git", "index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	head := "HEAD"
	for name, sample := range map[string]struct {
		scope    Scope
		approved string
	}{
		"staged lines":               {Scope{Staged: true}, "a1"},
		"all changes since a commit": {Scope{Ref: &head}, "a1,b1"},
		"the whole project":          {Scope{}, "a1,a2,b1,both"},
	} {
		t.Run(name, func(t *testing.T) {
			sample.scope.Directory = root
			guard, err := NewGuard(sample.scope, func(note string) { t.Log(note) })
			if err != nil {
				t.Fatal(err)
			}
			classified, err := Classify(root, Selection{Guard: guard, Findings: []*jsv.Object{
				fixOf("a1", replace("a.ts", 1, "first", "fixed")), fixOf("a2", replace("a.ts", 2, "second", "fixed")),
				fixOf("b1", replace("b.ts", 1, "first", "fixed")),
				fixOf("both", replace("a.ts", 1, "first", "fixed"), replace("a.ts", 2, "second", "fixed")),
			}})
			if err != nil {
				t.Fatal(err)
			}
			if found := ids(classified.Automatic); found != sample.approved {
				t.Errorf("approved %q, outside %q", found, refusedIDs(classified.OutsideScope))
			}
		})
	}
	if after, _ := os.ReadFile(index); string(after) != string(before) {
		t.Error("the Git index changed")
	}
}

func TestCallerRelativeWorkspaceKeepsProjectGitScope(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := project(t, map[string]string{
		"package.json":                `{"workspaces":["packages/*","shared"]}`,
		"packages/app/package.json":   `{"name":"client"}`,
		"packages/other/package.json": `{"name":"other"}`,
		"shared/package.json":         `{"name":"library"}`,
	})
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "base")
	before, after := "old\n", "new\n"
	for _, folder := range []string{"packages/app", "packages/other", "shared"} {
		put(t, before, root, folder, "index.ts")
	}
	gitIn(t, root, "add", "-A")
	put(t, before, root, "packages/app", "untracked.ts")
	caller := filepath.Join(root, "packages")
	request, err := parsedCommand(t, caller, false, "..", "--workspace", "./app", "--workspace", "./shared", "--staged")
	if err != nil {
		t.Fatal(err)
	}
	guard, err := NewGuard(request.scope, func(note string) { t.Log(note) })
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]bool{
		"packages/app/index.ts": true, "shared/index.ts": true,
		"packages/other/index.ts": false, "packages/app/untracked.ts": false,
	} {
		if allowed, err := guard.allows([]edit.Change{replace(file, 1, "old", "new")}); err != nil || allowed != want {
			t.Errorf("selection of %s: allowed=%t, err=%v", file, allowed, err)
		}
		update := fixwrite.Edit{File: filepath.Join(root, filepath.FromSlash(file)), Before: &before, After: &after}
		if err := guard.Validate([]fixwrite.Edit{update}); (err == nil) != want {
			t.Errorf("final check of %s: %v", file, err)
		}
	}
}

func TestMaintWorkspaceGuardKeepsBothRelativeMatches(t *testing.T) {
	root := project(t, map[string]string{
		"package.json":                `{"workspaces":["packages/*","app"]}`,
		"packages/app/package.json":   `{"name":"client"}`,
		"packages/other/package.json": `{"name":"other"}`,
		"app/package.json":            `{"name":"server"}`,
	})
	options := jsv.NewObject()
	options.Set("workspace", []any{"./app"})
	run := checkerFix{Session: &Session{Cwd: filepath.Join(root, "packages")}, project: root, scan: jsv.NewObject()}
	run.scan.Set("options", options)
	guard, err := run.maintGuard()
	if err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]bool{"packages/app": true, "app": true, "packages/other": false} {
		file := put(t, "old\n", root, folder, "index.ts")
		if allowed, err := guard.allows([]edit.Change{replace(file, 1, "old", "new")}); err != nil || allowed != want {
			t.Errorf("selection of %s: allowed=%t, err=%v", file, allowed, err)
		}
	}
}

func TestWorkspaceScope(t *testing.T) {
	outside := realFolder(t)
	put(t, `{"name":"outside"}`, outside, "package.json")
	root := project(t, map[string]string{"package.json": `{"workspaces":["packages/*","web"]}`,
		"packages/app/package.json": `{"name":"web"}`, "packages/app/orders.ts": "old\n",
		"packages/other/package.json": `{"name":"other"}`, "packages/other/orders.ts": "old\n"})
	linkFolder(t, outside, filepath.Join(root, "web"))
	guard, err := NewGuard(Scope{Directory: root, Workspaces: []string{"web"}}, func(note string) { t.Log(note) })
	if err != nil {
		t.Fatal(err)
	}
	before, after := "old\n", "new\n"
	for file, expected := range map[string]bool{"packages/app/orders.ts": true, "packages/other/orders.ts": false, "web/orders.ts": false} {
		if allowed, err := guard.allows([]edit.Change{replace(file, 1, "old", "new")}); err != nil || allowed != expected {
			t.Errorf("%s: %v, %v", file, allowed, err)
		}
		// The file can turn into another one between the choice of the fixes and the write.
		err := guard.Validate([]fixwrite.Edit{{File: filepath.Join(root, filepath.FromSlash(file)), Before: &before, After: &after}})
		if (err == nil) != expected || err != nil && !strings.Contains(err.Error(), "outside the selected workspace") {
			t.Errorf("the final check of %s: %v", file, err)
		}
	}
	if _, err := NewGuard(Scope{Directory: root, Workspaces: []string{"./web"}}, nil); err == nil || !strings.Contains(err.Error(), "must stay within the configured project") {
		t.Errorf("a package behind a link: %v", err)
	}
}

func TestStagedScopeIsCheckedAgainBeforeTheWrite(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	const staged = "export const keep=1;\nexport const value = 2;\n"
	for name, sample := range map[string]struct {
		unstages bool
		format   Formatter
		refused  bool
	}{
		"nothing changed":                   {},
		"the file leaves the index":         {unstages: true, refused: true},
		"the formatter edits another line":  {format: rewriting(new(int), "keep=1", "keep = 1"), refused: true},
		"the formatter edits the same line": {format: rewriting(new(int), "value = 3", "value =  3")},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"app.ts": "export const keep=1;\nexport const value = 1;\n"})
			gitIn(t, root, "init", "-q")
			gitIn(t, root, "add", "-A")
			gitIn(t, root, "commit", "-q", "-m", "base")
			put(t, staged, root, "app.ts")
			gitIn(t, root, "add", "-A")
			guard, err := NewGuard(Scope{Directory: root, Staged: true}, func(note string) { t.Log(note) })
			if err != nil {
				t.Fatal(err)
			}
			checks := 0
			_, err = Apply([]*jsv.Object{fixOf("1", replace("app.ts", 2, "export const value = 2;", "export const value = 3;"))}, Options{
				Directory: root, RequireAll: true, Format: sample.format,
				Validate: func(updates []fixwrite.Edit) error {
					if checks++; checks == 2 && sample.unstages {
						gitIn(t, root, "restore", "--staged", "app.ts")
					}
					return guard.Validate(updates)
				},
			})
			if sample.refused {
				if err == nil || !strings.Contains(err.Error(), "outside the verified changed lines") || textOf(t, root, "app.ts") != staged {
					t.Errorf("%v, app.ts %q", err, textOf(t, root, "app.ts"))
				}
			} else if err != nil || checks != 2 || textOf(t, root, "app.ts") == staged {
				t.Errorf("%v after %d checks, app.ts %q", err, checks, textOf(t, root, "app.ts"))
			}
		})
	}
}
