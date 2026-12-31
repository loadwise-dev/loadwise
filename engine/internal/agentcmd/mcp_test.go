package agentcmd

// test/shared/agent/review-mcp.test.ts, with scans replaced by a function.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
)

type reply struct {
	ID     any `json:"id"`
	Result struct {
		IsError         bool   `json:"isError"`
		ResultType      string `json:"resultType"`
		ProtocolVersion string `json:"protocolVersion"`
		Content         []struct {
			Text string `json:"text"`
		} `json:"content"`
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	} `json:"result"`
	Error struct {
		Code int `json:"code"`
	} `json:"error"`
}

type syncBuffer struct {
	mutex sync.Mutex
	bytes.Buffer
}

func (buffer *syncBuffer) Write(chunk []byte) (int, error) {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.Buffer.Write(chunk)
}

func (buffer *syncBuffer) lines() []string {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return strings.Split(strings.TrimSuffix(buffer.String(), "\n"), "\n")
}

type fakeScan func(ctx context.Context, directory string, flags []string) (scanResult, error)

func reportOf(report string) fakeScan {
	return func(context.Context, string, []string) (scanResult, error) {
		return scanResult{code: 1, stdout: report}, nil
	}
}

func testServer(directory string, scanner fakeScan) (*mcpServer, *syncBuffer, *syncBuffer) {
	PackageRoot = func() string { return filepath.Join("..", "..", "..") }
	output, log := &syncBuffer{}, &syncBuffer{}
	server := newMCPServer(directory, output, log)
	if scanner != nil {
		server.scanner = scanner
	}
	return server, output, log
}

func exchange(t *testing.T, server *mcpServer, output *syncBuffer, lines ...string) []reply {
	t.Helper()
	if err := server.serve(strings.NewReader(strings.Join(lines, "\n") + "\n")); err != nil {
		t.Fatal(err)
	}
	replies := []reply{}
	for _, line := range output.lines() {
		var parsed reply
		if err := json.Unmarshal([]byte(line), &parsed); err == nil {
			replies = append(replies, parsed)
		}
	}
	return replies
}

func message(id int, method, params string) string {
	encoded, _ := json.Marshal(id)
	if params != "" {
		params = `,"params":` + params
	}
	return `{"jsonrpc":"2.0","id":` + string(encoded) + `,"method":"` + method + `"` + params + `}`
}

func toolCall(id int, name, arguments string) string {
	return message(id, "tools/call", `{"name":"`+name+`","arguments":`+arguments+`}`)
}

func initialize(version string) string {
	return message(1, "initialize", `{"protocolVersion":"`+version+`"}`)
}

func TestMCPProtocol(t *testing.T) {
	server, output, _ := testServer(t.TempDir(), nil)
	replies := exchange(t, server, output, "{", message(1, "tools/list", ""), message(2, "initialize", `{"protocolVersion":"2025-06-18"}`),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`, message(3, "tools/list", ""), message(4, "ping", ""),
		message(5, "unrecognized", ""), toolCall(6, "run_fix", "{}"), message(7, "initialize", `{"protocolVersion":"unknown"}`))
	if len(replies) != 8 {
		t.Fatalf("%d replies", len(replies))
	}
	codes := map[int]int{0: -32700, 1: -32002, 5: -32601, 6: -32602}
	for index, code := range codes {
		if replies[index].Error.Code != code {
			t.Errorf("reply %d: code %d, want %d", index, replies[index].Error.Code, code)
		}
	}
	if replies[2].Result.ProtocolVersion != "2025-06-18" || replies[7].Result.ProtocolVersion != "2025-11-25" {
		t.Error("protocol negotiation", replies[2].Result.ProtocolVersion, replies[7].Result.ProtocolVersion)
	}
	if tools := replies[3].Result.Tools; len(tools) != 3 || tools[0].Name != checkName {
		t.Error("tools", tools)
	}
}

func TestMCPModernClients(t *testing.T) {
	server, output, _ := testServer(t.TempDir(), nil)
	meta := `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`
	replies := exchange(t, server, output, message(1, "server/discover", meta), message(2, "ping", meta),
		message(3, "server/discover", `{"_meta":{"io.modelcontextprotocol/protocolVersion":"unknown"}}`))
	if replies[0].Result.ResultType != "complete" || replies[1].Result.ResultType != "complete" || replies[2].Error.Code != -32022 {
		t.Errorf("%+v", replies)
	}
}

func TestMCPLines(t *testing.T) {
	ping := func(id int) string { return message(id, "ping", "") }
	cases := []struct {
		name, input string
		ids         []any
		codes       []int
	}{
		{"mixed endings", ping(1) + "\r" + ping(2) + "\n\n" + ping(3) + "\r\n" + ping(4), []any{1.0, 2.0, 3.0, 4.0}, []int{0, 0, 0, 0}},
		{"oversized is reported once and drained", strings.Repeat("a", maxMCPLineBytes+1) + "ignored\r\n" + ping(5), []any{nil, 5.0}, []int{-32700, 0}},
		{"at the limit", strings.Repeat(" ", maxMCPLineBytes) + "\n" + ping(6), []any{6.0}, []int{0}},
	}
	for _, each := range cases {
		server, output, _ := testServer(t.TempDir(), nil)
		replies := exchange(t, server, output, each.input)
		if len(replies) != len(each.ids) {
			t.Fatalf("%s: %d replies", each.name, len(replies))
		}
		for index, got := range replies {
			if got.ID != each.ids[index] || got.Error.Code != each.codes[index] {
				t.Errorf("%s: reply %d is %v %d", each.name, index, got.ID, got.Error.Code)
			}
		}
	}
}

func TestMCPBadArguments(t *testing.T) {
	cases := map[string]string{
		`{"nope":1}`:                         "Only checkers",
		`{"checkers":[]}`:                    "distinct checker names",
		`{"checkers":["perf"]}`:              "distinct checker names",
		`{"minImpact":"huge"}`:               "minImpact must be one of low, medium, high, critical.",
		`{"limit":26}`:                       "limit must be an integer between 1 and 25.",
		`{"limit":null}`:                     "limit must be",
		`{"staged":1}`:                       "must be booleans",
		`{"changedSince":"  --help  "}`:      "changedSince must be a nonempty Git ref.",
		`{"staged":true,"changedSince":"a"}`: "Choose one of",
		`{"workspace":["a","a"]}`:            "workspace must contain",
		`{"discardReportId":"x"}`:            "discardReportId must match",
	}
	for arguments, want := range cases {
		server, output, _ := testServer(t.TempDir(), reportOf("{}"))
		replies := exchange(t, server, output, initialize("2025-11-25"), toolCall(2, checkName, arguments))
		if got := replies[1].Result; !got.IsError || !strings.Contains(got.Content[0].Text, want) {
			t.Errorf("%s: %+v", arguments, got)
		}
	}
}

func TestMCPCancellationAndPing(t *testing.T) {
	var mutex sync.Mutex
	started := [][]string{}
	scanner := func(ctx context.Context, _ string, flags []string) (scanResult, error) {
		mutex.Lock()
		started = append(started, flags)
		first := len(started) == 1
		mutex.Unlock()
		if first {
			<-ctx.Done()
			return scanResult{}, ctx.Err()
		}
		return scanResult{stdout: "{}"}, nil
	}
	server, output, _ := testServer(t.TempDir(), scanner)
	reader, writer := io.Pipe()
	finished := make(chan error, 1)
	go func() { finished <- server.serve(reader) }()
	send := func(line string) { io.WriteString(writer, line+"\n") }
	await := func(count int) {
		deadline := time.Now().Add(10 * time.Second)
		for len(output.lines()) < count && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}
	cancel := func(id string) {
		send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":` + id + `}}`)
	}
	send(initialize("2025-11-25"))
	send(toolCall(2, checkName, `{"checkers":["performance"]}`))
	cancel(`"2"`)
	send(message(3, "ping", ""))
	await(2)
	send(toolCall(4, checkName, `{"checkers":["reliability"]}`))
	cancel("4")
	cancel("2")
	send(toolCall(5, checkName, `{"checkers":["security"]}`))
	await(3)
	writer.Close()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	ids := []any{}
	for _, line := range output.lines() {
		var parsed reply
		json.Unmarshal([]byte(line), &parsed)
		ids = append(ids, parsed.ID)
	}
	if len(ids) != 3 || ids[0] != 1.0 || ids[1] != 3.0 || ids[2] != 5.0 {
		t.Errorf("replies %v", ids)
	}
	if len(started) != 2 || started[1][1] != "sec" {
		t.Errorf("scans %v", started)
	}
}

func TestMCPBatches(t *testing.T) {
	scans := 0
	server, output, _ := testServer(t.TempDir(), func(context.Context, string, []string) (scanResult, error) {
		scans++
		return scanResult{stdout: "{}"}, nil
	})
	cancel := `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`
	scan := toolCall(2, checkName, "{}")
	replies := exchange(t, server, output, initialize("2025-03-26"), "["+scan+strings.Repeat(","+cancel, 32)+"]",
		"["+scan+","+cancel+","+message(3, "ping", "")+"]", toolCall(4, checkName, "{}"))
	lines := output.lines()
	if len(replies) < 3 || replies[1].Error.Code != -32600 || lines[2] != `[{"jsonrpc":"2.0","id":3,"result":{}}]` || scans != 1 {
		t.Errorf("scans %d, replies %v", scans, lines)
	}
}

func TestMCPPages(t *testing.T) {
	longRule := strings.Repeat("r", summaryRuleBudget)
	report := `{"performance":{"findings":[{"ruleId":"` + longRule + `","impactLevel":"high"},{"ruleId":"` + longRule + `"},` +
		`{"ruleId":"short","impactLevel":"odd","message":"` + strings.Repeat("\U0001F9ED", 16000) + `"}]},` +
		`"security":null,"reliability":{"findings":[],"skippedFiles":2},"_coverage":{"maintainability":{"status":"not-applicable"}}}`
	server, output, _ := testServer(t.TempDir(), reportOf(report))
	replies := exchange(t, server, output, initialize("2025-11-25"), toolCall(2, checkName, "{}"), toolCall(3, checkName, "{}"))
	first := replies[1].Result.Content
	if len(first) != 3 || !strings.Contains(replies[2].Result.Content[0].Text, "Unread pages remain.") {
		t.Fatalf("%+v", replies)
	}
	want := `{"exitCode":1,"byChecker":{"performance":3,"reliability":0},"incompleteCheckers":["reliability","security"],` +
		`"notApplicableCheckers":["maintainability"],"byImpact":{"high":1,"unknown":2},"distinctRules":2,"topRules":[{"ruleId":"short","count":1}]}`
	if first[2].Text != want {
		t.Errorf("summary %s", first[2].Text)
	}
	type page struct {
		ID          string `json:"id"`
		Text        string `json:"text"`
		NextOffset  *int   `json:"nextOffset"`
		TotalLength int    `json:"totalLength"`
	}
	var current page
	if err := json.Unmarshal([]byte(first[0].Text), &current); err != nil {
		t.Fatal(err)
	}
	whole := current.Text
	read := func(offset string) reply {
		output.mutex.Lock()
		output.Reset()
		output.mutex.Unlock()
		return exchange(t, server, output, toolCall(9, readName, `{"id":"`+current.ID+`","offset":`+offset+`}`))[0]
	}
	total := current.TotalLength
	for current.NextOffset != nil {
		encoded, _ := json.Marshal(*current.NextOffset)
		got := read(string(encoded))
		current.NextOffset = nil
		if err := json.Unmarshal([]byte(got.Result.Content[0].Text), &current); err != nil {
			t.Fatal(err)
		}
		whole += current.Text
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(whole), &event); err != nil || len(utf16.Encode([]rune(whole))) != total {
		t.Fatal("the pages do not rebuild the report", err)
	}
	for offset, want := range map[string]string{"-1": "Invalid report offset.", "1.5": "Invalid report offset.",
		"99999999": "Offset exceeds the report length."} {
		if got := read(offset); !got.Result.IsError || got.Result.Content[0].Text != want {
			t.Errorf("offset %s: %+v", offset, got.Result)
		}
	}
	if server.scan.readThrough != total {
		t.Error("read through", server.scan.readThrough, total)
	}
}

func TestMCPScanFailures(t *testing.T) {
	project := t.TempDir()
	cases := []struct {
		name   string
		result scanResult
		err    error
		want   string
		logged bool
	}{
		{"usage error inside the project", scanResult{code: 2, stderr: "Project config does not exist: " + filepath.Join(project, "no.json") + "\n"}, nil,
			"Loadwise check failed: Project config does not exist: no.json", false},
		{"usage error outside the project", scanResult{code: 2, stderr: "Project config does not exist: " + filepath.Join(t.TempDir(), "secret user", "no.json") + "\n"}, nil,
			"Loadwise check failed: Project config does not exist: <path>", false},
		{"unknown error", scanResult{code: 2, stderr: "boom at " + project + "\n" + "more"}, nil,
			"Loadwise tool failed. See the server log for details.", true},
		{"crash", scanResult{code: 3, stderr: "Invalid thing"}, nil, "Loadwise tool failed. See the server log for details.", true},
		{"no start", scanResult{}, errors.New("mock spawn failure"), "Loadwise tool failed. See the server log for details.", true},
		{"too large", scanResult{code: 2, overflowed: true}, nil, "Loadwise check failed: Report too large for MCP.", false},
	}
	for _, each := range cases {
		server, output, log := testServer(project, func(context.Context, string, []string) (scanResult, error) { return each.result, each.err })
		replies := exchange(t, server, output, initialize("2025-11-25"), toolCall(2, checkName, "{}"))
		if got := replies[1].Result; !got.IsError || !strings.HasPrefix(got.Content[0].Text, each.want) {
			t.Errorf("%s: %+v", each.name, got)
		}
		if logged := len(log.lines()[0]) > 0; logged != each.logged {
			t.Errorf("%s: log %q", each.name, log.lines())
		}
	}
}

func TestMCPHidesLocalPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		for message, want := range map[string]string{
			"Invalid config /work/app/loadwise.json: bad":   "Invalid config loadwise.json: bad",
			"ENOENT: open '/home/some user/x'":              "ENOENT: open '<path>'",
			"Cannot load /home/me/a b/c.json, see and/or x": "Cannot load <path>, see and/or x",
		} {
			if got := withoutLocalPaths(message, "/work/app"); got != want {
				t.Errorf("%q: %q", message, got)
			}
		}
		return
	}
	root := `C:\work\app`
	for message, want := range map[string]string{
		`Invalid config C:\work\app\loadwise.json: bad`:         "Invalid config loadwise.json: bad",
		`Invalid config c:/WORK/app/a.json`:                     "Invalid config a.json",
		`No such project directory: C:\work\app`:                "No such project directory: .",
		`Invalid C:\work\app-other\secret.json: bad`:            "Invalid <path>: bad",
		`ENOENT: open 'D:\Users\A B\x.json'`:                    "ENOENT: open '<path>'",
		`Cannot load \\server\share\A B\x.json (denied)`:        "Cannot load <path> (denied)",
		`Invalid module file:///C:/Users/me/x.js. Try again`:    "Invalid module <path>. Try again",
		`Invalid {"at":"C:\\Users\\me\\x"} and/or --min-impact`: `Invalid {"at":"<path>"} and/or --min-impact`,
		`Invalid path /home/me/x`:                               "Invalid path <path>",
	} {
		if got := withoutLocalPaths(message, root); got != want {
			t.Errorf("%q: %q, want %q", message, got, want)
		}
	}
}

func TestMCPSavedReports(t *testing.T) {
	state, project := t.TempDir(), t.TempDir()
	t.Setenv("LOCALAPPDATA", state)
	t.Setenv("XDG_STATE_HOME", state)
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	real, err := fixhistory.RealPath(project)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(real))
	inbox := filepath.Join(state, "loadwise", "review-history", hex.EncodeToString(sum[:])+fixhistory.PendingSuffix)
	directory, _ := json.Marshal(real)
	for _, id := range []string{"run-1-aaaaaa", "run-2-bbbbbb"} {
		envelope := filepath.Join(inbox, id)
		if err := os.MkdirAll(envelope, 0o700); err != nil {
			t.Fatal(err)
		}
		event := `{"version":1,"command":"check","directory":` + string(directory) + `,"report":{}}`
		if err := os.WriteFile(filepath.Join(envelope, "report.json"), []byte(event), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	server, output, _ := testServer(project, nil)
	replies := exchange(t, server, output, initialize("2025-11-25"), toolCall(2, listName, "{}"),
		toolCall(3, readName, `{"id":"run-2-bbbbbb"}`), toolCall(4, readName, `{"id":"run-9-cccccc"}`), toolCall(5, listName, `{"x":1}`))
	if got := replies[1].Result.Content[0].Text; got != `{"reports":[{"id":"run-2-bbbbbb"},{"id":"run-1-aaaaaa"}]}` {
		t.Error("list", got)
	}
	if replies[2].Result.IsError || !strings.Contains(replies[2].Result.Content[0].Text, `"report":{}`) {
		t.Error("read", replies[2].Result)
	}
	if replies[3].Result.Content[0].Text != "Report unavailable in this project." || !replies[4].Result.IsError {
		t.Error("refusals", replies[3].Result, replies[4].Result)
	}
}

func TestMCPCommand(t *testing.T) {
	PackageRoot = func() string { return "root" }
	cases := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"mcp", "--help"}, 0, mcpUsage},
		{[]string{"mcp", "a", "b"}, 2, mcpUsage},
		{[]string{"mcp", "no such folder"}, 2, "Expected a project directory."},
		{[]string{"mcp", ".", "--print-config"}, 0, `"agent",`},
	}
	for _, each := range cases {
		var stdout, stderr bytes.Buffer
		if code := Run(each.args, &stdout, &stderr); code != each.code || !strings.Contains(stdout.String()+stderr.String(), each.want) {
			t.Errorf("%v: %d %s%s", each.args, code, stdout.String(), stderr.String())
		}
	}
}

type closedPipe struct{}

func (closedPipe) Write([]byte) (int, error) { return 0, errors.New("the pipe is closed") }

func TestMCPClosedClientStopsTheScan(t *testing.T) {
	stopped := make(chan struct{})
	server, _, log := testServer(t.TempDir(), func(ctx context.Context, _ string, _ []string) (scanResult, error) {
		<-ctx.Done()
		close(stopped)
		return scanResult{}, ctx.Err()
	})
	reader, writer := io.Pipe()
	defer writer.Close()
	server.stdout = closedPipe{}
	code := make(chan int, 1)
	go func() { code <- serveUntilStopped(server, reader, log) }()
	// A modern call needs no handshake; the ping is the reply that cannot be written.
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`
	io.WriteString(writer, message(1, "tools/call", `{`+meta+`,"name":"loadwise_check"}`)+"\n")
	time.Sleep(100 * time.Millisecond)
	io.WriteString(writer, message(2, "ping", "")+"\n")
	select {
	case got := <-code:
		if got != 1 || len(log.lines()[0]) != 0 {
			t.Error("exit", got, log.lines())
		}
		<-stopped
	case <-time.After(20 * time.Second):
		t.Fatal("the server did not end")
	}
}
