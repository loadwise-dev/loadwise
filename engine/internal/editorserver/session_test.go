package editorserver

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsonrpc"
)

// The test binary stands in for the engine and for a checker: a scan of a folder answers with the report
// fakeReportVariable holds, and helperVariable makes it a checker that hangs or leaves a descendant behind.
const (
	fakeReportVariable = "LOADWISE_TEST_SCAN_REPORT"
	runLogVariable     = "LOADWISE_TEST_RUN_LOG"
	helperVariable     = "LOADWISE_TEST_HELPER"
	// checkerPidVariable names the file a hanging checker of a served editor writes its process id to.
	checkerPidVariable = "LOADWISE_TEST_CHECKER_PID"
)

func TestMain(m *testing.M) {
	switch os.Getenv(helperVariable) {
	case "report":
		os.Stdout.WriteString(`{"findings":[]}`)
		os.Exit(0)
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "hang-and-tell":
		if os.WriteFile(os.Getenv(checkerPidVariable), []byte(strconv.Itoa(os.Getpid())), 0o666) != nil {
			os.Exit(3)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	case "serve":
		os.Setenv(helperVariable, "hang-and-tell")
		os.Exit(Run(Options{Input: os.Stdin, Output: os.Stdout, Engine: os.Args[0], PackageRoot: os.TempDir()}, ""))
	case "leave-descendant":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), helperVariable+"=sleep")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if child.Start() != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}
	if report := os.Getenv(fakeReportVariable); report != "" && len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		if log, err := os.OpenFile(os.Getenv(runLogVariable), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666); err == nil {
			log.WriteString(strings.Join(os.Args[1:], " ") + "\n")
			log.Close()
		}
		if os.Args[1] != "check" {
			os.Stdout.WriteString(`{"findings":[]}`)
			os.Exit(0)
		}
		os.Stdout.WriteString(report)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

type testClient struct {
	t        *testing.T
	writer   *jsonrpc.Writer
	incoming chan map[string]any
	next     int
	seen     []map[string]any
}

func (c *testClient) send(message map[string]any) {
	message["jsonrpc"] = "2.0"
	encoded, err := json.Marshal(message)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.writer.Write(encoded); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testClient) notify(method string, params any) {
	c.send(map[string]any{"method": method, "params": params})
}

// until reads messages, answering the server's requests, until one matches.
func (c *testClient) until(what string, matches func(map[string]any) bool) map[string]any {
	deadline := time.After(30 * time.Second)
	for {
		select {
		case message := <-c.incoming:
			c.seen = append(c.seen, message)
			if message["id"] != nil && message["method"] != nil {
				c.send(map[string]any{"id": message["id"], "result": nil})
			}
			if matches(message) {
				return message
			}
		case <-deadline:
			c.t.Fatalf("no %s; received %v", what, c.seen)
		}
	}
}

func (c *testClient) request(method string, params any) any {
	c.next++
	id := c.next
	c.send(map[string]any{"id": id, "method": method, "params": params})
	answer := c.until(method+" answer", func(message map[string]any) bool {
		return message["method"] == nil && message["id"] == float64(id)
	})
	if answer["error"] != nil {
		c.t.Fatalf("%s: %v", method, answer["error"])
	}
	return answer["result"]
}

func (c *testClient) diagnosticsFor(uri string, count int) []any {
	published := c.until("diagnostics", func(message map[string]any) bool {
		return message["method"] == "textDocument/publishDiagnostics" && member(message, "params", "uri") == uri &&
			len(member(message, "params", "diagnostics").([]any)) == count
	})
	return member(published, "params", "diagnostics").([]any)
}

func TestServerPublishesDismissesAndRestores(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CACHE_HOME"} {
		t.Setenv(name, home)
	}
	source := filepath.Join(root, "app.ts")
	large := filepath.Join(root, "large.ts")
	for filename, text := range map[string]string{source: "const smile = '😀'; slow(smile);\n", large: strings.Repeat("//\n", maxEditorDocumentBytes/3+1)} {
		if err := os.WriteFile(filename, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	// A repository with Python in it makes the server ask Git which files are selected.
	writeFiles(t, root, map[string]string{"queue.py": "print(1)\n"})
	if output, err := exec.Command("git", "init", "--quiet", root).CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, output)
	}
	found := func(file string) map[string]any {
		return map[string]any{"ruleId": "slow-call", "file": file, "line": 1, "column": 21, "severity": "warning", "message": "Slow call."}
	}
	none := map[string]any{"findings": []any{}}
	report, err := json.Marshal(map[string]any{"performance": map[string]any{"findings": []any{found("app.ts"), found("large.ts")}},
		"reliability": none, "maintainability": none, "security": none, "accessibility": none})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeReportVariable, string(report))

	engine, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	input, clientOutput := io.Pipe()
	clientInput, output := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		exit <- Run(Options{Input: input, Output: output, Engine: engine, PackageRoot: t.TempDir()}, "")
	}()
	client := &testClient{t: t, writer: jsonrpc.NewWriter(clientOutput), incoming: make(chan map[string]any, 100)}
	go func() {
		reader := jsonrpc.NewReader(clientInput)
		for {
			data, err := reader.Read()
			if err != nil {
				return
			}
			var message map[string]any
			if json.Unmarshal(data, &message) == nil {
				client.incoming <- message
			}
		}
	}()

	uri := fileURI(source)
	expectRequestError := func(method string, code int) {
		t.Helper()
		client.send(map[string]any{"id": "rejected", "method": method, "params": map[string]any{}})
		answer := client.until(method+" rejection", func(message map[string]any) bool {
			return message["id"] == "rejected"
		})
		if got := member(answer, "error", "code"); got != float64(code) {
			t.Errorf("%s: expected error %d, got %v", method, code, answer)
		}
	}
	expectRequestError("textDocument/hover", -32002)
	client.request("initialize", map[string]any{"rootUri": fileURI(root), "capabilities": map[string]any{}})
	expectRequestError("initialize", -32600)
	client.notify("initialized", map[string]any{})
	diagnostics := client.diagnosticsFor(uri, 1)
	if start := member(diagnostics[0], "range", "start", "character"); start != float64(20) {
		t.Errorf("columns count UTF-16 units: %v", start)
	}
	scanned := func(message map[string]any) bool {
		text, _ := member(message, "params", "message").(string)
		return strings.Contains(text, "loadwise sec-polyglot — ")
	}
	if !slices.ContainsFunc(client.seen, scanned) {
		client.until("the polyglot scan", scanned)
	}
	logged := 0
	for _, message := range client.seen {
		if text, _ := member(message, "params", "message").(string); strings.Contains(text, "larger than 4 MB") {
			logged++
		}
	}
	if logged != 1 {
		t.Errorf("the file over 4 MB was logged %d times", logged)
	}

	actions := client.request("textDocument/codeAction", map[string]any{"textDocument": map[string]any{"uri": uri},
		"range": member(diagnostics[0], "range"), "context": map[string]any{"diagnostics": diagnostics}}).([]any)
	var dismiss any
	for _, action := range actions {
		if member(action, "command", "command") == commandDismiss {
			dismiss = member(action, "command")
			break
		}
	}
	if dismiss == nil {
		t.Fatalf("no dismissal action in %v", actions)
	}
	client.send(map[string]any{"id": "dismiss", "method": "workspace/executeCommand", "params": dismiss})
	client.diagnosticsFor(uri, 0)
	if written, err := os.ReadFile(filepath.Join(root, ".loadwise", "dismissed.json")); err != nil || !strings.Contains(string(written), "slow-call") {
		t.Fatalf("dismissals: %s %v", written, err)
	}
	client.send(map[string]any{"id": "restore", "method": "workspace/executeCommand", "params": map[string]any{"command": commandRestoreDismissed}})
	client.diagnosticsFor(uri, 1)

	client.request("shutdown", nil)
	expectRequestError("workspace/executeCommand", -32600)
	client.notify("exit", nil)
	select {
	case code := <-exit:
		if code != 0 {
			t.Errorf("exit code %d", code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the server did not exit")
	}
}
