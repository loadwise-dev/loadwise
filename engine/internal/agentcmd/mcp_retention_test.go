package agentcmd

// Cases of review-mcp.test.ts that replaced Node's process functions: which unread pages are kept, what a saved report
// must be to be read, and how a scan process is bounded and stopped.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
)

type toolAnswer struct {
	isError bool
	content []string
}

// session calls one tool at a time on a server that already agreed on the protocol.
func session(t *testing.T, server *mcpServer, output *syncBuffer) func(name, arguments string) toolAnswer {
	t.Helper()
	exchange(t, server, output, initialize("2025-11-25"))
	return func(name, arguments string) toolAnswer {
		t.Helper()
		output.mutex.Lock()
		output.Reset()
		output.mutex.Unlock()
		replies := exchange(t, server, output, toolCall(9, name, arguments))
		if len(replies) != 1 {
			t.Fatal("replies", output.lines())
		}
		answer := toolAnswer{isError: replies[0].Result.IsError}
		for _, content := range replies[0].Result.Content {
			answer.content = append(answer.content, content.Text)
		}
		return answer
	}
}

type savedPage struct {
	ID          string `json:"id"`
	Text        string `json:"text"`
	NextOffset  *int   `json:"nextOffset"`
	TotalLength int    `json:"totalLength"`
}

func pageOf(t *testing.T, answer toolAnswer) savedPage {
	t.Helper()
	var page savedPage
	if answer.isError || json.Unmarshal([]byte(answer.content[0]), &page) != nil || page.ID == "" {
		t.Fatalf("not a page: %.300v", answer)
	}
	return page
}

func readArguments(id string, offset int) string {
	return `{"id":"` + id + `","offset":` + strconv.Itoa(offset) + `}`
}

func longReport() string {
	return `{"performance":{"findings":[{"message":"` + strings.Repeat("\U0001F9ED", 16000) + `"}]}}`
}

func TestMCPKeepsUnreadPagesUntilTheyAreRead(t *testing.T) {
	scans := 0
	server, output, _ := testServer(t.TempDir(), func(context.Context, string, []string) (scanResult, error) {
		scans++
		if scans == 1 {
			return scanResult{code: 1, stdout: longReport()}, nil
		}
		return scanResult{stdout: "{}"}, nil
	})
	call := session(t, server, output)
	first := pageOf(t, call(checkName, "{}"))
	read := func(offset int) savedPage { return pageOf(t, call(readName, readArguments(first.ID, offset))) }
	refused := func(arguments, want string) {
		t.Helper()
		if got := call(checkName, arguments); !got.isError || !strings.Contains(got.content[0], want) {
			t.Errorf("%s: %.300v", arguments, got)
		}
	}
	// A jump to the end leaves the gap unread.
	read(first.TotalLength - 1)
	refused("{}", "offset "+strconv.Itoa(*first.NextOffset))
	middle := read(*first.NextOffset)
	if again := read(0); middle.NextOffset == nil || again.Text != first.Text || again.NextOffset == nil || *again.NextOffset != *first.NextOffset {
		t.Fatal("the first page changed")
	}
	// A retry of an earlier page does not move the cursor back.
	refused("{}", "offset "+strconv.Itoa(*middle.NextOffset))
	for _, discard := range []string{`false`, `""`, `"wrong-id"`} {
		refused(`{"discardReportId":`+discard+`}`, "discardReportId must match")
	}
	refused(`{"discardReportId":"`+first.ID+`","limit":-1}`, "limit must be")
	if scans != 1 {
		t.Fatal("scans", scans)
	}
	last := read(*middle.NextOffset)
	if last.NextOffset != nil || len(utf16.Encode([]rune(first.Text+middle.Text+last.Text))) != first.TotalLength {
		t.Fatal("the pages do not add up")
	}
	// The last page can be read again until a check succeeds.
	if again := read(*middle.NextOffset); again.Text != last.Text {
		t.Error("retry", again)
	}
	if got := call(checkName, "{}"); got.isError || scans != 2 {
		t.Fatal(got, scans)
	}
	if got := call(readName, readArguments(first.ID, *middle.NextOffset)); !got.isError {
		t.Error("the replaced report is still served", got)
	}
}

func TestMCPDiscardNeedsTheCurrentScan(t *testing.T) {
	scans := 0
	server, output, _ := testServer(t.TempDir(), func(context.Context, string, []string) (scanResult, error) {
		scans++
		if scans == 1 {
			return scanResult{code: 1, stdout: longReport()}, nil
		}
		return scanResult{stdout: "{}"}, nil
	})
	call := session(t, server, output)
	first := pageOf(t, call(checkName, "{}"))
	foreignServer, foreignOutput, _ := testServer(server.directory, reportOf("{}"))
	if got := session(t, foreignServer, foreignOutput)(readName, `{"id":"`+first.ID+`"}`); !got.isError || got.content[0] != "Report unavailable in this project." {
		t.Error("another session read the scan", got)
	}
	discard := `{"discardReportId":"` + first.ID + `"}`
	if got := call(checkName, discard); got.isError || scans != 2 {
		t.Fatal(got, scans)
	}
	if got := call(checkName, discard); !got.isError || scans != 2 {
		t.Error("an old id discarded again", got, scans)
	}
}

func TestMCPRunsTheNextCheckAfterAFailedOne(t *testing.T) {
	scans := 0
	server, output, log := testServer(t.TempDir(), func(context.Context, string, []string) (scanResult, error) {
		scans++
		if scans == 1 {
			return scanResult{}, errors.New("mock spawn failure")
		}
		return scanResult{stdout: "{}"}, nil
	})
	replies := exchange(t, server, output, initialize("2025-11-25"), toolCall(2, checkName, "{}"), toolCall(3, checkName, "{}"))
	if len(replies) != 3 || !replies[1].Result.IsError || replies[2].Result.IsError || scans != 2 {
		t.Fatal(scans, output.lines())
	}
	if !strings.Contains(strings.Join(log.lines(), "\n"), "mock spawn failure") {
		t.Error(log.lines())
	}
}

func TestMCPPassesScopeAndLimitOn(t *testing.T) {
	findings := []string{}
	for index := range 75 {
		rule, impact := "second", "high"
		if index < 60 {
			rule = "first"
		}
		if index < 50 {
			impact = "critical"
		}
		findings = append(findings, `{"ruleId":"`+rule+`","impactLevel":"`+impact+`","message":"`+strings.Repeat("x", 160)+`"}`)
	}
	var flags []string
	server, output, _ := testServer(t.TempDir(), func(_ context.Context, _ string, given []string) (scanResult, error) {
		flags = given
		return scanResult{code: 1, stdout: `{"reliability":{"findings":[` + strings.Join(findings, ",") + `]}}`}, nil
	})
	got := session(t, server, output)(checkName, `{"uncommitted":true,"minImpact":"high","limit":1}`)
	impact := slices.Index(flags, "--min-impact")
	if !slices.Contains(flags, "--uncommitted") || impact < 0 || flags[impact+1] != "high" {
		t.Error(flags)
	}
	if len(got.content) != 3 || !strings.Contains(got.content[2], `"byImpact":{"critical":50,"high":25},"distinctRules":2,"topRules":[{"ruleId":"first","count":60}]`) {
		t.Errorf("%.600v", got.content)
	}
}

func TestMCPReadsOnlyItsOwnValidSavedReports(t *testing.T) {
	state := t.TempDir()
	t.Setenv("LOCALAPPDATA", state)
	t.Setenv("XDG_STATE_HOME", state)
	save := func(id, note string) (project, file string) {
		t.Helper()
		project = t.TempDir()
		if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		real, err := fixhistory.RealPath(project)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(real))
		envelope := filepath.Join(state, "loadwise", "review-history", hex.EncodeToString(sum[:])+fixhistory.PendingSuffix, id)
		if err := os.MkdirAll(envelope, 0o700); err != nil {
			t.Fatal(err)
		}
		directory, _ := json.Marshal(real)
		file = filepath.Join(envelope, "report.json")
		event := `{"version":1,"command":"fix","directory":` + string(directory) + `,"report":{"note":"` + note + `"}}`
		if err := os.WriteFile(file, []byte(event), 0o600); err != nil {
			t.Fatal(err)
		}
		return project, file
	}
	emoji := strings.Repeat("\U0001F958", 9000)
	// The note starts one unit later in the second report, so one of the two has a pair on the page boundary.
	for _, shift := range []string{"", "a"} {
		project, file := save("run-1-aaaaaa", shift+emoji)
		server, output, _ := testServer(project, nil)
		call := session(t, server, output)
		first := pageOf(t, call(readName, `{"id":"run-1-aaaaaa"}`))
		// Later pages of the report being paged come from memory.
		content, err := os.ReadFile(file)
		if err != nil || os.Remove(file) != nil {
			t.Fatal(err)
		}
		second := pageOf(t, call(readName, readArguments("run-1-aaaaaa", *first.NextOffset)))
		if second.NextOffset != nil || !strings.Contains(first.Text+second.Text, shift+emoji) || strings.ContainsRune(first.Text+second.Text, '\uFFFD') {
			t.Error("pages", shift, len(first.Text), len(second.Text))
		}
		units := utf16.Encode([]rune(first.Text + second.Text))
		split := slices.IndexFunc(units, func(unit uint16) bool { return unit >= 0xdc00 && unit <= 0xdfff })
		if err := os.WriteFile(file, content, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, offset := range []int{split, -1, first.TotalLength} {
			if got := call(readName, readArguments("run-1-aaaaaa", offset)); !got.isError {
				t.Error("offset", offset, got)
			}
		}
	}

	project, file := save("run-2-bbbbbb", "mine")
	_, foreign := save("run-3-cccccc", "foreign")
	server, output, _ := testServer(project, nil)
	call := session(t, server, output)
	for _, id := range []string{"run-3-cccccc", foreign, "../run-2-bbbbbb"} {
		encoded, _ := json.Marshal(id)
		if got := call(readName, `{"id":`+string(encoded)+`}`); !got.isError || strings.Contains(got.content[0], `"note"`) {
			t.Error(id, got)
		}
	}
	if got := call(listName, `{"directory":"`+filepath.ToSlash(filepath.Dir(foreign))+`"}`); !got.isError {
		t.Error("list took a directory", got)
	}
	// A report copied over from another project is not this project's.
	other, err := os.ReadFile(foreign)
	if err != nil || os.WriteFile(file, other, 0o600) != nil {
		t.Fatal(err)
	}
	if got := call(readName, `{"id":"run-2-bbbbbb"}`); !got.isError || strings.Contains(got.content[0], "foreign") {
		t.Error("a replaced report was read", got)
	}
}

// The scan is a process: it is stopped with its tree when cancelled or when its report outgrows the limit.
func TestMCPBoundsAndStopsTheScanProcess(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is not installed")
	}
	limit := maxScanOutputBytes
	t.Cleanup(func() { maxScanOutputBytes = limit })
	maxScanOutputBytes = 1000
	run := func(ctx context.Context, script string) (scanResult, error) {
		started := time.Now()
		result, err := runBounded(ctx, exec.Command(node, "-e", script))
		if time.Since(started) > 30*time.Second {
			t.Error("the process was not stopped", script)
		}
		return result, err
	}
	const hang = "setInterval(() => {}, 1000);"
	result, err := run(context.Background(), "process.stdout.write('x'.repeat(5000)); "+hang)
	if err != nil || !result.overflowed || result.stdout != "" || result.stderr != "" {
		t.Error("overflow", result, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if result, err := run(ctx, hang); !errors.Is(err, context.DeadlineExceeded) || result.stdout != "" {
		t.Error("cancel", result, err)
	}
	if result, err := run(context.Background(), "console.log('{}'); process.exitCode = 1;"); err != nil || result.code != 1 || result.stdout != "{}\n" {
		t.Error("report", result, err)
	}
}
