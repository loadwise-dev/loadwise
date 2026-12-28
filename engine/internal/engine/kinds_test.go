package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

type echoPayload struct {
	Text string `json:"text"`
}

type echoResult struct {
	Text        string `json:"text"`
	PackageRoot string `json:"packageRoot"`
	Document    string `json:"document"`
	GitEnabled  bool   `json:"gitEnabled"`
}

func init() {
	RegisterScanKind(ScanKind{Name: "echo", UsesGit: true, Handler: func(run *KindRun, payload json.RawMessage) (any, error) {
		var request echoPayload
		if err := json.Unmarshal(payload, &request); err != nil {
			return nil, err
		}
		rule.ProgramOfFS(run.FS).NoteOnce("echo-key", "Note: echo "+request.Text)
		rule.ProgramOfFS(run.FS).Note("plain")
		document, _ := scanservice.ParsedDocument(run.Scan, "astro", "/repo/a.astro")
		result := &echoResult{Text: request.Text, PackageRoot: scanservice.PackageRoot(run.Scan), Document: string(document)}
		func() {
			defer func() { result.GitEnabled = recover() == nil }()
			scanservice.RequireGit()
		}()
		return result, nil
	}})
	RegisterScanKind(ScanKind{Name: "broken", UsesGit: true, Handler: func(*KindRun, json.RawMessage) (any, error) {
		scanservice.RequireGit()
		panic("boom")
	}})
}

func runReplies(t *testing.T, request *protocol.Request) []protocol.Reply {
	t.Helper()
	var output bytes.Buffer
	if err := Run(request, &output); err != nil {
		t.Fatal(err)
	}
	var replies []protocol.Reply
	for line := range strings.SplitSeq(strings.TrimSpace(output.String()), "\n") {
		var reply protocol.Reply
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		replies = append(replies, reply)
	}
	return replies
}

func TestEchoScanKindRoundTrips(t *testing.T) {
	replies := runReplies(t, &protocol.Request{
		Version:     protocol.Version,
		PackageRoot: `C:\pkg`,
		Documents:   []protocol.ParsedDocument{{Kind: "astro", File: "/repo/a.astro", Document: json.RawMessage("null")}},
		Scans:       []protocol.ScanRequest{{Kind: "echo", Payload: json.RawMessage(`{"text":"hi"}`)}, {Kind: "broken"}, {Kind: "missing"}},
	})
	if replies[0].Kind != "hello" || replies[0].Version != protocol.Version {
		t.Fatalf("hello: %+v", replies[0])
	}
	if got := strings.Join(replies[0].ScanKinds, ","); !strings.Contains(got, "echo") {
		t.Fatalf("hello scanKinds %q lacks echo", got)
	}
	echo := replies[1]
	if echo.Kind != "scan" || echo.Scan != "echo" {
		t.Fatalf("echo reply: %+v", echo)
	}
	var result echoResult
	if err := json.Unmarshal(echo.Result, &result); err != nil {
		t.Fatal(err)
	}
	want := echoResult{Text: "hi", PackageRoot: "C:/pkg", Document: "null", GitEnabled: true}
	if result != want {
		t.Fatalf("echo result %+v, want %+v", result, want)
	}
	wantNotes := []protocol.Note{{Key: "echo-key", Line: "Note: echo hi"}, {Line: "plain"}}
	if len(echo.Notes) != 2 || echo.Notes[0] != wantNotes[0] || echo.Notes[1] != wantNotes[1] {
		t.Fatalf("notes %+v, want %+v", echo.Notes, wantNotes)
	}
	if replies[2].Kind != "error" || replies[2].Scan != "broken" || !strings.Contains(replies[2].Message, "boom") {
		t.Fatalf("broken reply: %+v", replies[2])
	}
	if replies[3].Kind != "error" || replies[3].Scan != "missing" {
		t.Fatalf("missing reply: %+v", replies[3])
	}
	if replies[len(replies)-1].Kind != "done" {
		t.Fatalf("last reply: %+v", replies[len(replies)-1])
	}
	var gitOutside bool
	func() {
		defer func() { gitOutside = recover() == nil }()
		scanservice.RequireGit()
	}()
	if gitOutside {
		t.Fatal("git stays enabled after the scan kind")
	}
}

func TestOmitInputsPreservesProgramOutcome(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "index.ts")
	if err := os.WriteFile(source, []byte("export const value = 1;\n"), 0600); err != nil {
		t.Fatal(err)
	}
	scan := func(omitInputs bool) protocol.Reply {
		request := &protocol.Request{
			Version: protocol.Version, CurrentDirectory: root, OmitInputs: omitInputs,
			Jobs: []protocol.Job{{Roots: []string{source}, Inputs: []string{source}}},
		}
		replies := runReplies(t, request)
		if len(replies) != 3 {
			t.Fatalf("expected hello, outcome and done replies, got %d", len(replies))
		}
		if replies[1].Outcome == nil || len(replies[1].Outcome.Scanned) != 1 {
			t.Fatalf("expected a completed program job, got %+v", replies[1])
		}
		return replies[1]
	}
	tracked := scan(false)
	plain := scan(true)
	if tracked.Inputs == nil || len(tracked.Inputs.Files) == 0 || plain.Inputs != nil {
		t.Fatal("the caller's choice of input tracking was not respected")
	}
	if !reflect.DeepEqual(tracked.Outcome, plain.Outcome) {
		t.Fatal("disabling input tracking changed the scan")
	}
}

func TestOlderProtocolsKeepTheirShape(t *testing.T) {
	var output bytes.Buffer
	err := Run(&protocol.Request{Version: 2, Scans: []protocol.ScanRequest{{Kind: "echo"}}}, &output)
	if err == nil || !strings.Contains(err.Error(), "protocol") {
		t.Fatalf("a version 2 request with scans: %v", err)
	}
	for _, version := range []int{1, 2} {
		replies := runReplies(t, &protocol.Request{Version: version})
		if replies[0].Kind != "hello" || replies[len(replies)-1].Kind != "done" || len(replies) != 2 {
			t.Fatalf("version %d replies: %+v", version, replies)
		}
	}
}

func TestNotesTravelAsLinesBeforeVersionThree(t *testing.T) {
	run := &scanRun{request: &protocol.Request{Version: 2}}
	notes := []rule.Note{{Key: "k", Line: "keyed"}, {Line: "plain"}}
	reply := run.withNotes(&protocol.Reply{Kind: "outcome"}, notes)
	if len(reply.Notes) != 0 || len(reply.Stderr) != 2 || reply.Stderr[0] != "keyed" {
		t.Fatalf("version 2 reply: %+v", reply)
	}
	run.request.Version = 3
	reply = run.withNotes(&protocol.Reply{Kind: "outcome"}, notes)
	if len(reply.Stderr) != 0 || len(reply.Notes) != 2 || reply.Notes[0].Key != "k" {
		t.Fatalf("version 3 reply: %+v", reply)
	}
	encoded, _ := json.Marshal(reply.Notes)
	if string(encoded) != `[["k","keyed"],["","plain"]]` {
		t.Fatalf("notes encode as %s", encoded)
	}
}
