package plan

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func TestMaintUsesResolvedChildDirectoryOnce(t *testing.T) {
	cwd := t.TempDir()
	root, alias := filepath.Join(cwd, "project"), filepath.Join(cwd, "alias")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.ts"), []byte("export const value = 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if output, err := exec.Command("node", "-e", "require('fs').symlinkSync(...process.argv.slice(1), 'junction')", root, alias).CombinedOutput(); err != nil {
			t.Fatalf("create junction: %v %s", err, output)
		}
	} else if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	checkMaintRoot(t, cwd, root, alias)
}

func TestMaintWorkspaceKeepsOneChildAtCwd(t *testing.T) {
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "web"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"package.json":     `{"workspaces":["web"]}`,
		"web/package.json": `{"name":"web"}`,
		"web/file.ts":      "export const value = 1",
	} {
		if err := os.WriteFile(filepath.Join(cwd, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	checkMaintRoot(t, cwd, cwd, "--workspace", "web")
}

func checkMaintRoot(t *testing.T, cwd, root string, args ...string) {
	t.Helper()
	var starts atomic.Int32
	options := Options{Engine: func(*protocol.Request) ([]*protocol.Reply, error) {
		starts.Add(1)
		return maintReplies(), nil
	}}
	built, err := options.Build(cwd, append([]string{"check", "--only", "maint"}, args...), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if len(built.Children) != 1 || built.Children[0].Maint == nil {
		t.Fatalf("expected one maintainability child, got %+v", built.Children)
	}
	scan := built.Children[0].Maint.Wait()
	childRoot := resolvePath(cwd, built.Children[0].Argv[1])
	if scan.Root != root || childRoot != root || starts.Load() != 1 {
		t.Fatalf("scan root %s, child root %s, engine starts %d", scan.Root, childRoot, starts.Load())
	}
}

// heldScan starts a maint run whose Polyglot and Engine are the given stand-ins.
func heldScan(t *testing.T, analyze func(PolyglotRequest) (PolyglotResult, error),
	engine func(request *protocol.Request, await func() (json.RawMessage, bool)) ([]*protocol.Reply, error)) *MaintScan {
	t.Helper()
	root := t.TempDir()
	for file, source := range map[string]string{"app.ts": "export const app = 1;", "other.py": "print(1)"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	getenv := func(string) string { return "" }
	check, err := lwconfig.ParseCommandLine([]string{"check"}, root, getenv)
	if err != nil {
		t.Fatal(err)
	}
	var await func() (json.RawMessage, bool)
	options := Options{
		Polyglot:     analyze,
		HoldPolyglot: func(_ string, held func() (json.RawMessage, bool)) { await = held },
		Engine:       func(request *protocol.Request) ([]*protocol.Reply, error) { return engine(request, await) },
	}
	return startMaint(options, check, root, files.NewWorkingTree(), getenv).scan
}

func maintReplies(notes ...string) []*protocol.Reply {
	reply := &protocol.Reply{Kind: "scan", Scan: "maint", Result: json.RawMessage(`{"findings":[]}`)}
	for _, note := range notes {
		reply.Notes = append(reply.Notes, protocol.Note{Line: note})
	}
	return []*protocol.Reply{reply}
}

func TestMaintScanOverlapsPolyglotAndKeepsNoteOrder(t *testing.T) {
	scanning := make(chan struct{})
	scan := heldScan(t, func(PolyglotRequest) (PolyglotResult, error) {
		<-scanning
		return PolyglotResult{Analysis: json.RawMessage(`{"findings":[]}`), Notes: []string{"polyglot"}}, nil
	}, func(request *protocol.Request, await func() (json.RawMessage, bool)) ([]*protocol.Reply, error) {
		close(scanning)
		if analysis, ok := await(); !ok || string(analysis) != `{"findings":[]}` {
			t.Errorf("await returned %s, %v", analysis, ok)
		}
		var payload struct{ PolyglotToken string }
		if len(request.Scans) != 1 || json.Unmarshal(request.Scans[0].Payload, &payload) != nil || payload.PolyglotToken == "" {
			t.Errorf("request without a token: %+v", request)
		}
		return maintReplies("engine"), nil
	}).Wait()
	if scan.Err != nil || scan.Unsupported != "" || !slices.Equal(scan.Stderr, []string{"polyglot", "engine"}) {
		t.Fatalf("%v %q %q", scan.Err, scan.Unsupported, scan.Stderr)
	}
}

func TestMaintScanPolyglotFailureWins(t *testing.T) {
	engineFailure := func(_ *protocol.Request, _ func() (json.RawMessage, bool)) ([]*protocol.Reply, error) {
		return nil, errors.New("engine broke")
	}
	failed := heldScan(t, func(PolyglotRequest) (PolyglotResult, error) {
		return PolyglotResult{}, errors.New("ast-grep broke")
	}, engineFailure).Wait()
	if failed.Err == nil || failed.Err.Message != "ast-grep broke" || failed.Err.ExitCode != 1 || failed.Unsupported != "" {
		t.Fatalf("%v %q", failed.Err, failed.Unsupported)
	}
	declined := heldScan(t, func(PolyglotRequest) (PolyglotResult, error) {
		return PolyglotResult{Unsupported: "declined"}, nil
	}, engineFailure).Wait()
	if declined.Err != nil || declined.Unsupported != "declined" {
		t.Fatalf("%v %q", declined.Err, declined.Unsupported)
	}
}

func TestMaintScanWaitsForPolyglotWhenTheEngineReturnsEarly(t *testing.T) {
	release, returned := make(chan struct{}), make(chan struct{})
	scan := heldScan(t, func(PolyglotRequest) (PolyglotResult, error) {
		<-release
		return PolyglotResult{Unsupported: "declined"}, nil
	}, func(_ *protocol.Request, _ func() (json.RawMessage, bool)) ([]*protocol.Reply, error) {
		defer close(returned)
		return maintReplies("engine"), nil
	})
	<-returned
	select {
	case <-scan.done:
		t.Fatal("the scan ended before its analysis")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if scan.Wait().Unsupported != "declined" || len(scan.Stderr) != 0 {
		t.Fatalf("%q %q", scan.Unsupported, scan.Stderr)
	}
}

func TestSettlePolyglot(t *testing.T) {
	analysisFailure := startPolyglot(func(PolyglotRequest) (PolyglotResult, error) {
		return PolyglotResult{}, errors.New("first")
	}, PolyglotRequest{})
	run := &maintRun{pending: analysisFailure, err: &Error{Message: "later"}}
	run.settlePolyglot()
	if run.err.Message != "first" {
		t.Fatalf("a failure found after Polyglot started won: %v", run.err)
	}

	run = &maintRun{pending: startPolyglot(func(PolyglotRequest) (PolyglotResult, error) { panic("boom") }, PolyglotRequest{})}
	if _, ok := run.pending.await(); ok {
		t.Fatal("await accepted a panicked analysis")
	}
	defer func() {
		if recovered := recover(); recovered != "boom" {
			t.Fatalf("recovered %v", recovered)
		}
	}()
	run.settlePolyglot()
}
