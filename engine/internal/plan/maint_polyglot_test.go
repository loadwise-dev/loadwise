package plan

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

// heldScan starts a maint run whose Polyglot and Engine are the given stand-ins.
func heldScan(t *testing.T, analyze func(PolyglotRequest) (PolyglotResult, error),
	engine func(request []byte, await func() (json.RawMessage, bool)) ([]*protocol.Reply, error)) *MaintScan {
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
		Engine:       func(request []byte) ([]*protocol.Reply, error) { return engine(request, await) },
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
	}, func(request []byte, await func() (json.RawMessage, bool)) ([]*protocol.Reply, error) {
		close(scanning)
		if analysis, ok := await(); !ok || string(analysis) != `{"findings":[]}` {
			t.Errorf("await returned %s, %v", analysis, ok)
		}
		var decoded struct {
			Scans []struct {
				Payload struct{ PolyglotToken string }
			}
		}
		if err := json.Unmarshal(request, &decoded); err != nil || len(decoded.Scans) != 1 || decoded.Scans[0].Payload.PolyglotToken == "" {
			t.Errorf("request without a token: %v %s", err, request)
		}
		return maintReplies("engine"), nil
	}).Wait()
	if scan.Err != nil || scan.Unsupported != "" || !slices.Equal(scan.Stderr, []string{"polyglot", "engine"}) {
		t.Fatalf("%v %q %q", scan.Err, scan.Unsupported, scan.Stderr)
	}
}

func TestMaintScanPolyglotFailureWins(t *testing.T) {
	engineFailure := func(_ []byte, _ func() (json.RawMessage, bool)) ([]*protocol.Reply, error) {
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
	}, func(_ []byte, _ func() (json.RawMessage, bool)) ([]*protocol.Reply, error) {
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
