package checkrun

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
)

// capturedChild is what the Node parent receives from the shared source child (pillars.ts spawnChecker), as a
// capture script records it: the envelope by report name, the child's stderr and its signals.
type capturedChild struct {
	Args              []string `json:"args"`
	Code              int      `json:"code"`
	Stderr            string   `json:"stderr"`
	HasAutomaticFixes bool     `json:"hasAutomaticFixes"`
	Envelope          map[string]struct {
		Code         int    `json:"code"`
		Stdout       string `json:"stdout"`
		FindingCount *int   `json:"findingCount"`
	} `json:"envelope"`
}

// TestSourceChildParity compares sourceRuns with a recorded Node source child. It runs only when
// LOADWISE_SOURCE_PARITY names the recording and LOADWISE_SOURCE_PARITY_DIR the project it was recorded in;
// LOADWISE_SOURCE_PARITY_ARGS is the check's command line as JSON (default ["check"]). LOADWISE_SOURCE_PARITY_OUT
// receives the Go runs and LOADWISE_SOURCE_PARITY_REQUESTS (a folder) each engine request, for comparison.
func TestSourceChildParity(t *testing.T) {
	recording, directory := os.Getenv("LOADWISE_SOURCE_PARITY"), os.Getenv("LOADWISE_SOURCE_PARITY_DIR")
	if recording == "" || directory == "" {
		t.Skip("set LOADWISE_SOURCE_PARITY and LOADWISE_SOURCE_PARITY_DIR")
	}
	raw, err := os.ReadFile(recording)
	if err != nil {
		t.Fatal(err)
	}
	var captured capturedChild
	if err := json.Unmarshal(raw, &captured); err != nil {
		t.Fatal(err)
	}
	t.Chdir(directory)
	argv := []string{"check"}
	if args := os.Getenv("LOADWISE_SOURCE_PARITY_ARGS"); args != "" {
		if err := json.Unmarshal([]byte(args), &argv); err != nil {
			t.Fatal(err)
		}
	}
	packageRoot := os.Getenv("LOADWISE_PACKAGE_ROOT")
	session := engine.NewSession()
	var requests atomic.Int32
	run := func(request []byte) ([]*protocol.Reply, error) {
		if folder := os.Getenv("LOADWISE_SOURCE_PARITY_REQUESTS"); folder != "" {
			name := fmt.Sprintf("go-%03d.json", requests.Add(1))
			if err := os.WriteFile(filepath.Join(folder, name), request, 0o644); err != nil {
				return nil, err
			}
		}
		decoded := &protocol.Request{}
		if err := json.Unmarshal(request, decoded); err != nil {
			return nil, err
		}
		return session.Run(decoded)
	}
	built, err := plan.Options{PackageRoot: packageRoot, Engine: run, Polyglot: polyglotScan(packageRoot)}.Build(directory, argv, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	context := &Context{Options: Options{Cwd: directory, Argv: argv, PackageRoot: packageRoot}, Plan: built, Session: session,
		Env: newEnv(directory, session), Getenv: os.Getenv}
	var child *plan.Child
	for index := range built.Children {
		if built.Children[index].Source != nil {
			child = &built.Children[index]
		}
	}
	if child == nil {
		t.Fatal("the plan has no source child")
	}
	if strings.Join(child.Argv, " ") != strings.Join(captured.Args, " ") {
		t.Errorf("argv: planned %q, recorded %q", child.Argv, captured.Args)
	}
	runs, err := context.sourceRuns(child)
	if err != nil {
		t.Fatal(err)
	}
	var written strings.Builder
	first := true
	for _, command := range child.Source.Source.Commands {
		name := reportNames[command]
		got, want := runs[command], captured.Envelope[name]
		if got == nil {
			t.Errorf("%s: no run", name)
			continue
		}
		fmt.Fprintf(&written, "== %s code %d count %v fixes %v\n%s", name, got.Code, countOf(got.FindingCount), got.HasAutomaticFixes, got.Stdout)
		if got.Code != want.Code {
			t.Errorf("%s: code %d, Node %d", name, got.Code, want.Code)
		}
		if countOf(got.FindingCount) != countOf(want.FindingCount) {
			t.Errorf("%s: finding count %s, Node %s", name, countOf(got.FindingCount), countOf(want.FindingCount))
		}
		if difference := firstDifference(got.Stdout, want.Stdout); difference != "" {
			t.Errorf("%s stdout differs at %s", name, difference)
		}
		if first {
			first = false
			written.WriteString("== stderr\n" + got.Stderr)
			if difference := firstDifference(got.Stderr, captured.Stderr); difference != "" {
				t.Errorf("stderr differs at %s", difference)
			}
			if got.HasAutomaticFixes != captured.HasAutomaticFixes {
				t.Errorf("automatic fixes %v, Node %v", got.HasAutomaticFixes, captured.HasAutomaticFixes)
			}
		}
	}
	if out := os.Getenv("LOADWISE_SOURCE_PARITY_OUT"); out != "" {
		if err := os.WriteFile(filepath.Clean(out), []byte(written.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func countOf(count *int) string {
	if count == nil {
		return "none"
	}
	return fmt.Sprint(*count)
}
