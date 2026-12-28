package system

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func TestGitGuard(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("program job ran git")
		}
	}()
	RunGit(".", []string{"rev-parse", "--show-toplevel"})
}

func TestGitInventoryArguments(t *testing.T) {
	t.Setenv("WP_TEST_DATABASE_URL", "test")
	t.Setenv("LC_ALL", "example")
	for _, probe := range []bool{false, true} {
		args := []string{"ls-files", "--cached"}
		if probe {
			args = []string{"config", "--local", "--list"}
		}
		command := GitInventoryCommand(filepath.Join(t.TempDir(), "git"), "checkout", "engine", args, probe)
		environment := command.Env
		if !slices.Equal(command.Args[1:], gitArguments("checkout", "engine", args, nil, false)) {
			t.Errorf("unexpected inventory arguments %q", command.Args)
		}
		if slices.Contains(environment, "WP_TEST_DATABASE_URL=test") {
			t.Fatal("connection variable passed to git")
		}
		locale := "LC_ALL=example"
		if probe {
			locale = "LC_ALL=C"
		}
		if !slices.Contains(environment, locale) {
			t.Fatal("wrong locale")
		}
	}
	for _, args := range [][]string{
		{"rev-parse", "--show-cdup"}, {"rev-parse", "--show-toplevel"}, {"rev-parse", "--absolute-git-dir"},
		{"ls-files", "-s", "-v", "--cached", "--others", "--exclude-standard", "-z", "--", "."},
		{"ls-files", "-s", "-v", "-z", "--cached", "--", "."},
		{"ls-files", "-s", "-v", "-z", "--cached", "--others", "--exclude-standard", "--", "."},
		{"grep", "-I", "-l", "-z", "-E", "-e", "pattern", "--", "."},
		{"config", "--local", "--includes", "-z", "--list"}, {"config", "--worktree", "--includes", "-z", "--list"},
	} {
		expected := []string{"--no-optional-locks", "-c", "core.fsmonitor=false"}
		if args[0] != "rev-parse" {
			expected = append(expected, "-c", "core.hooksPath=engine")
		}
		expected = append(expected, "-C", "checkout")
		expected = append(expected, args...)
		if actual := gitArguments("checkout", "engine", args, nil, false); !slices.Equal(expected, actual) {
			t.Errorf("got %q want %q", actual, expected)
		}
	}
}

func TestGitWorkingTreeArguments(t *testing.T) {
	for _, command := range []string{"diff", "diff-files", "diff-index", "status"} {
		for _, prefix := range [][]string{nil, {"-c", "core.quotepath=false", "-c", "diff.noprefix=false"}} {
			args := append(slices.Clone(prefix), command, "--", "status")
			original := slices.Clone(args)
			got := gitArguments("checkout", "engine", args, nil, false)
			want := []string{"-C", "checkout"}
			want = append(want, prefix...)
			want = append(want, command, "--ignore-submodules=all", "--", "status")
			if len(got) < len(want) || !slices.Equal(got[len(got)-len(want):], want) || !slices.Equal(args, original) {
				t.Errorf("%q produced %q, want suffix %q without changing the input", original, got, want)
			}
		}
	}
	args := []string{"ls-files", "--", "diff"}
	if got := gitArguments("checkout", "engine", args, nil, true); slices.Contains(got, "--ignore-submodules=all") {
		t.Errorf("treated a file name as a command: %q", got)
	}
}

func TestGitHeadQueryRequiresConfig(t *testing.T) {
	args := []string{"rev-parse", "--verify", "--quiet", "HEAD^{commit}"}
	if repositoryQuery(args) {
		t.Fatal("object resolution needs the repository settings")
	}
	overrides, err := (&gitConfig{partial: true}).overrides()
	if err != nil {
		t.Fatal(err)
	}
	got := gitArguments("checkout", "engine", args, overrides, true)
	if index := slices.Index(got, noLazyFetch); index < 0 || index >= slices.Index(got, revParse) {
		t.Errorf("expected partial clone option before rev-parse: %q", got)
	}
}

func TestGitConfig(t *testing.T) {
	var settings gitConfig
	settings.read("extensions.worktreeconfig\ntrue\x00filter.example.clean\nignored\x00remote.origin.promisor\noff\x00")
	if !settings.worktree || settings.partial {
		t.Fatal(settings)
	}
	settings.read("filter.example.process\nignored\x00remote.origin.partialclonefilter\nblob:none\x00")
	actual, err := settings.overrides()
	expected := []string{"--no-lazy-fetch", "-c", "filter.example.clean=", "-c", "filter.example.smudge=", "-c", "filter.example.process=", "-c", "filter.example.required=false"}
	if err != nil || !slices.Equal(actual, expected) {
		t.Fatal(actual, err)
	}
	settings.read("filter.invalid=name.clean\nignored\x00")
	if _, err := settings.overrides(); err == nil {
		t.Fatal("unexpressible filter accepted")
	}
}
func TestGitInventoryNodeParity(t *testing.T) {
	corpus := os.Getenv("LOADWISE_GIT_TEST_CORPUS")
	if corpus == "" {
		t.Skip("set LOADWISE_GIT_TEST_CORPUS and build dist to compare Node inventories")
	}
	defer scanservice.EnableGit()()
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	for _, folder := range []string{root, nested} {
		if output, err := exec.Command(GitExecutable(root), "init", "-q", folder).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, output)
		}
		if err := os.WriteFile(filepath.Join(folder, "index.ts"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	linkType := "dir"
	if runtime.GOOS == "windows" {
		linkType = "junction"
	}
	if output, err := exec.Command("node", "-e", "require('fs').symlinkSync(...process.argv.slice(1))", nested, filepath.Join(root, "alias"), linkType).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, output)
	}
	for _, directory := range []string{root, filepath.Join(corpus, "rallly"), filepath.Join(corpus, "dittofeed"), filepath.Join(corpus, "documenso")} {
		t.Run(filepath.Base(directory), func(t *testing.T) {
			const compare = "import {listFiles} from './dist/lib/shared/system/project-files.js';console.log(JSON.stringify(listFiles(process.argv[1])))"
			command := exec.Command("node", "--input-type=module", "-e", compare, directory)
			command.Dir = "../../../.."
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("%v %.300s", err, output)
			}
			var expected []string
			if err := json.Unmarshal(output, &expected); err != nil {
				t.Fatal(err)
			}
			actual, err := ListFiles(osvfs.FS(), filepath.ToSlash(directory), InventoryOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for index, file := range expected {
				expected[index] = filepath.ToSlash(file)
			}
			if !slices.Equal(expected, actual) {
				t.Fatalf("Node %d and Go %d inventories differ", len(expected), len(actual))
			}
			t.Logf("%d files", len(actual))
		})
	}
}

func TestGitUnavailable(t *testing.T) {
	defer scanservice.EnableGit()()
	t.Setenv("PATH", strings.Join([]string{".", "node_modules"}, string(os.PathListSeparator)))
	run := RunGit(".", []string{"rev-parse", "--show-toplevel"})
	if run.OK || !run.NotFound || ErrorCode(run.Error) != "ENOENT" || run.Status != nil {
		t.Fatal(run)
	}
}

func TestGitDisabledFixture(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file.ts"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	files, err := ListFilesWithoutGit(osvfs.FS(), filepath.ToSlash(root), InventoryOptions{})
	if err != nil || !slices.Equal(files, []string{"file.ts"}) {
		t.Fatal(files, err)
	}
}
