package checkrun

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

// maintParityVariables name the corpus folders to scan (separated by the list separator) and the folder the maint
// child's run is written to, for comparison with Node's spawnChecker of the same argv.
const (
	maintParityReposVariable = "LOADWISE_MAINT_PARITY_REPOS"
	maintParityOutVariable   = "LOADWISE_MAINT_PARITY_OUT"
)

// TestMaintChildRuns runs the maint child of `loadwise check --only maint` in each named folder and writes its
// ChildRun (or the reason it falls back) as <out>/<folder name>.go.json.
func TestMaintChildRuns(t *testing.T) {
	repos, out := os.Getenv(maintParityReposVariable), os.Getenv(maintParityOutVariable)
	if repos == "" || out == "" {
		t.Skipf("set %s and %s", maintParityReposVariable, maintParityOutVariable)
	}
	packageRoot, _ := filepath.Abs("../../..")
	for _, repo := range filepath.SplitList(repos) {
		name := filepath.Base(repo)
		t.Run(name, func(t *testing.T) {
			record := map[string]any{}
			started := time.Now()
			run, argv, err := runMaintChild(repo, packageRoot)
			record["seconds"] = time.Since(started).Seconds()
			record["argv"] = argv
			if err != nil {
				record["fallback"] = err.Error()
			} else {
				record["code"], record["stdout"], record["stderr"] = run.Code, run.Stdout, run.Stderr
				if run.HasAutomaticFixes {
					record["hasAutomaticFixes"] = true
				}
				if run.FindingCount != nil {
					record["findingCount"] = *run.FindingCount
				}
			}
			encoded, _ := json.MarshalIndent(record, "", "  ")
			if err := os.WriteFile(filepath.Join(out, name+".go.json"), encoded, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: %.1fs %v", name, record["seconds"], record["fallback"])
		})
	}
}

func runMaintChild(repo, packageRoot string) (*text.ChildRun, []string, error) {
	session := engine.NewSession()
	run := func(request []byte) ([]*protocol.Reply, error) {
		decoded := &protocol.Request{}
		if err := json.Unmarshal(request, decoded); err != nil {
			return nil, err
		}
		return session.Run(decoded)
	}
	getenv := func(name string) string {
		if name == "LOADWISE_NO_CACHE" {
			return "1"
		}
		return os.Getenv(name)
	}
	options := Options{Cwd: repo, Argv: []string{"check", "--only", "maint"}, Getenv: getenv, PackageRoot: packageRoot}
	built, err := plan.Options{PackageRoot: packageRoot, Engine: run,
		Polyglot: polyglotScan(packageRoot)}.Build(repo, options.Argv, getenv)
	if err != nil {
		return nil, nil, err
	}
	context := &Context{Options: options, Plan: built, Session: session, Env: newEnv(repo, session), Getenv: getenv,
		check: built.Check}
	for index := range built.Children {
		child := &built.Children[index]
		if child.Maint == nil {
			continue
		}
		childRun, err := context.maintRun(child)
		return childRun, child.Argv, err
	}
	return nil, nil, fmt.Errorf("no maint child in %s", strings.Join(options.Argv, " "))
}

func TestFilterMaintToWorkspaces(t *testing.T) {
	findings := []*jsv.Object{
		jsv.NewObject(jsv.Member{Key: "file", Value: "packages/a/src/index.ts"}),
		jsv.NewObject(jsv.Member{Key: "file", Value: "packages/ab/src/index.ts"}),
		jsv.NewObject(jsv.Member{Key: "file", Value: "packages/b/src/index.ts"}),
		jsv.NewObject(jsv.Member{Key: "message", Value: "no file"}),
	}
	got := filterMaintToWorkspaces(findings, []string{"packages/a"})
	if len(got) != 1 || got[0].Str("file") != "packages/a/src/index.ts" {
		t.Fatalf("got %d findings, want only packages/a/src/index.ts", len(got))
	}
}

func TestWorkspaceSelectedDirectories(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("package.json", `{"name":"root","workspaces":["packages/*"]}`)
	mustWrite("packages/a/package.json", `{"name":"@scope/a"}`)
	mustWrite("packages/a/tsconfig.json", `{}`)
	mustWrite("packages/b/package.json", `{"name":"@scope/b"}`)

	folders, err := workspace.SelectedDirectories(root, []string{"@scope/a", "@scope/b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 2 || folders[0] != "packages/a" || folders[1] != "packages/b" {
		t.Fatalf("got %v, want [packages/a packages/b]", folders)
	}
}
