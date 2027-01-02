package tui

// check-tui-actions.test.ts: the browser against a fake terminal, scan, fixer, editor and clipboard.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

type fakeScreen struct {
	frames   []string
	columns  int
	rows     int
	stalled  bool
	drain    func()
	restored int
}

func (s *fakeScreen) Write(text string, drained func()) bool {
	s.frames = append(s.frames, text)
	if s.stalled {
		s.drain = drained
	}
	return !s.stalled
}

func (s *fakeScreen) Size() (int, int) { return s.columns, s.rows }
func (s *fakeScreen) Restore()         { s.restored++ }

type fakeProcess struct {
	result  chan Result
	stopped int
}

func (p *fakeProcess) Wait() Result { result := <-p.result; p.result <- result; return result }
func (p *fakeProcess) Stop() {
	p.stopped++
	select {
	case p.result <- Result{Code: 2}:
	default:
	}
}

type view struct {
	t         *testing.T
	screen    *fakeScreen
	c         *controller
	scans     []*fakeProcess
	fixes     []FixRequest
	processes []*fakeProcess
	opened    []string
	copied    []string
	succeeds  bool
	timeout   func()
	waits     []time.Duration
}

func (v *view) Start(request FixRequest) Process {
	v.fixes = append(v.fixes, request)
	process := &fakeProcess{result: make(chan Result, 1)}
	v.processes = append(v.processes, process)
	return process
}

type options struct {
	windows bool
	rows    int
	code    int
}

func newView(t *testing.T, report any, given options) *view {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	v := &view{t: t, screen: &fakeScreen{columns: 180, rows: 30}, succeeds: true}
	if given.rows != 0 {
		v.screen.rows = given.rows
	}
	parsed, err := parseScan(Result{Code: given.code, Stdout: string(raw)}, "project", "/work")
	if err != nil {
		t.Fatal(err)
	}
	v.c = newController(session{
		screen: v.screen, fixer: v, windows: given.windows, cwd: "/work",
		project: ProjectOptions{Directory: "project"},
		scan: func() Process {
			process := &fakeProcess{result: make(chan Result, 1)}
			v.scans = append(v.scans, process)
			return process
		},
		open: func(path string, _, _ *float64) bool { v.opened = append(v.opened, path); return v.succeeds },
		copy: func(text string) bool { v.copied = append(v.copied, text); return v.succeeds },
		after: func(wait time.Duration, run func()) func() {
			v.waits, v.timeout = append(v.waits, wait), run
			return func() {}
		},
	}, parsed, given.code)
	v.c.render()
	return v
}

var namedTestKeys = map[string]key{
	"return": {name: "return"}, "backspace": {name: "backspace"}, "escape": {name: "escape"},
	"up": {name: "up"}, "down": {name: "down"}, "home": {name: "home"}, "end": {name: "end"},
	"pageup": {name: "pageup"}, "pagedown": {name: "pagedown"}, "ctrl+c": {name: "c", ctrl: true},
}

// keys types each argument: a named key, or text.
func (v *view) keys(inputs ...string) {
	for _, input := range inputs {
		if pressed, ok := namedTestKeys[input]; ok {
			v.c.keypress(keypress{pressed: pressed})
			continue
		}
		v.c.keypress(keypress{text: input, pressed: key{name: input}})
	}
}

// pump runs the next posted event.
func (v *view) pump() {
	v.t.Helper()
	select {
	case event := <-v.c.events:
		event()
	case <-time.After(5 * time.Second):
		v.t.Fatal("no event")
	}
}

func (v *view) finishFix(report any) {
	raw, _ := json.Marshal(report)
	v.processes[len(v.processes)-1].result <- Result{Stdout: string(raw)}
	v.pump()
}

func (v *view) finishScan(report any, code int, stderr string) {
	raw, _ := json.Marshal(report)
	v.scans[len(v.scans)-1].result <- Result{Code: code, Stdout: string(raw), Stderr: stderr}
	v.pump()
}

func (v *view) frame() string { return v.screen.frames[len(v.screen.frames)-1] }

func (v *view) expect(pattern string) {
	v.t.Helper()
	if !strings.Contains(v.frame(), pattern) {
		v.t.Fatalf("no %q in %q", pattern, v.frame())
	}
}

func (v *view) left(code int) {
	v.t.Helper()
	if !v.c.cleanedUp || v.c.exitCode != code {
		v.t.Fatalf("left=%v with %d, want %d", v.c.cleanedUp, v.c.exitCode, code)
	}
}

type object_ = map[string]any

func testFinding(id, message, safety string) object_ {
	return object_{"id": id, "file": "src/app.ts", "line": 1, "ruleId": "example", "message": message,
		"fix": object_{"safety": safety, "changes": []any{
			object_{"file": "src/app.ts", "line": 1, "before": "before", "after": "after"}}}}
}

func performance(findings ...object_) object_ {
	if findings == nil {
		findings = []object_{}
	}
	return object_{"performance": object_{"findings": findings}}
}

func TestReopeningDetailStartsAtTheTop(t *testing.T) {
	message := "First line\n" + strings.Repeat("More detail\n", 20)
	browser := newView(t, performance(testFinding("a", message, "safe")), options{rows: 14})
	browser.keys("]", "l")
	if browser.c.state.detailScroll == 0 {
		t.Fatal("expanding an open pane lost its scroll position")
	}
	browser.keys("escape", "]", "l")
	if browser.c.state.detailScroll != 0 {
		t.Fatal("reopened pane skipped the start of the finding")
	}
}

func TestEscapeClearsSearchWhenDetailIsHidden(t *testing.T) {
	for _, scenario := range []struct {
		query         string
		rows          int
		selectFinding bool
	}{
		{query: "no match", rows: 30},
		{query: "first", rows: 30},
		{query: "first", rows: 7, selectFinding: true},
	} {
		browser := newView(t, performance(testFinding("a", "first", "safe")), options{rows: scenario.rows})
		browser.keys("/", scenario.query, "return")
		if scenario.selectFinding {
			browser.keys("j")
		}
		browser.keys("escape")
		if browser.c.state.query != "" || browser.c.cleanedUp {
			t.Errorf("Escape did not clear search for %+v", scenario)
		}
	}
}

func TestSearchMatchesDisplayedRuleAndPlatformPathSeparators(t *testing.T) {
	orders := testFinding("orders", "first", "safe")
	orders["file"] = "src/orders.ts"
	users := testFinding("users", "second", "safe")
	users["file"] = "web\\users.ts"
	other := testFinding("other", "mentions src/orders.ts", "safe")
	other["ruleId"] = "another-rule"
	browser := newView(t, performance(orders, users, other), options{})
	browser.keys("3")
	var ordersAlias, usersAlias []string
	if filepath.Separator == '\\' {
		ordersAlias, usersAlias = []string{"orders"}, []string{"users"}
	}
	for _, scenario := range []struct {
		search string
		want   []string
	}{
		{"Performance/Example", []string{"orders", "users"}},
		{"src\\ORDERS.ts", ordersAlias},
		{"web/users.ts:1", usersAlias},
		{"reliability/example", nil},
	} {
		browser.keys("/", scenario.search, "return")
		rows := browser.c.getRows()
		targets := bulkSafeTargets(browser.c.state, row{})
		if len(rows) != len(scenario.want) || len(targets) != len(scenario.want) {
			t.Fatalf("search %q: %d rows and %d bulk targets, want %v", scenario.search, len(rows), len(targets), scenario.want)
		}
		for index, id := range scenario.want {
			if rows[index].finding.ID != id || targets[index].ID != id {
				t.Fatalf("search %q: row %d should select and target %s", scenario.search, index, id)
			}
		}
		browser.keys("escape")
	}
}

func TestPOSIXSearchKeepsLiteralBackslashesDistinctForBulkFixes(t *testing.T) {
	if filepath.Separator != '/' {
		t.Skip("literal backslashes in filenames require POSIX paths")
	}
	nested := testFinding("nested", "first", "safe")
	nested["file"] = "src/app.ts"
	literal := testFinding("literal", "second", "safe")
	literal["file"] = "src\\app.ts"
	browser := newView(t, performance(nested, literal), options{})
	browser.keys("3")
	for search, want := range map[string]string{"src/app.ts": "nested", "src\\app.ts": "literal"} {
		browser.keys("/", search, "return")
		rows := browser.c.getRows()
		targets := bulkSafeTargets(browser.c.state, row{})
		if len(rows) != 1 || rows[0].finding.ID != want || len(targets) != 1 || targets[0].ID != want {
			t.Fatalf("search %q should show and target only %s", search, want)
		}
		browser.keys("escape")
	}
}

func TestViewSwitchKeepsFilteredSelectionAndRowOrder(t *testing.T) {
	first := testFinding("first", "keep", "safe")
	selected := testFinding("selected", "keep", "safe")
	selected["file"], selected["ruleId"] = "src/z.ts", "unused"
	browser := newView(t, performance(first, selected, testFinding("excluded", "omit", "safe")), options{rows: 8})
	browser.keys("3", "/", "keep", "return", "G")
	for _, modeKey := range []string{"1", "2", "3", "2", "1"} {
		browser.keys(modeKey)
		current := browser.c.state
		rows := browser.c.getRows()
		finding := findingAt(rows, current.cursor)
		if current.query != "keep" || finding == nil || finding.ID != "selected" {
			t.Fatalf("lost filtered selection in %s mode", current.mode)
		}
		expected := *current
		if browser.frame() != frameOf(&expected, browser.screen.columns, browser.screen.rows, false) {
			t.Fatalf("cached %s frame differs from a fresh render", current.mode)
		}
	}
	browser.keys("0", "3")
	if rows := browser.c.getRows(); len(rows) != 3 {
		t.Fatalf("filter reset left %d rows, want 3", len(rows))
	}
}

func TestFixableFilterKeepsTallViewportAfterFix(t *testing.T) {
	findings := make([]object_, 60)
	for index := range findings {
		findings[index] = testFinding(formatNumber(float64(index)), "item", "safe")
		findings[index]["line"] = index + 1
	}
	browser := newView(t, performance(findings...), options{rows: 43})
	browser.keys("3", "x")
	for range 30 {
		browser.keys("j")
	}
	browser.keys("f")
	browser.finishFix(object_{"applied": browser.fixes[0].IDs})
	if browser.c.state.counts.fixed != 1 || browser.c.state.cursor != 30 || browser.c.state.scrollTop != 0 {
		t.Fatalf("fixed %d, cursor %d, scroll top %d", browser.c.state.counts.fixed, browser.c.state.cursor, browser.c.state.scrollTop)
	}
}

func TestBulkFixesOnlySafeMatchesOfTheGroupAndTracksPartialSuccess(t *testing.T) {
	other := testFinding("e", "match", "safe")
	other["file"] = "other.ts"
	v := newView(t, performance(testFinding("a", "match", "safe"), testFinding("b", "match", "safe"),
		testFinding("c", "excluded", "safe"), testFinding("d", "match", "unsafe"), other), options{})
	v.keys("2", "/", "match", "return", "F")
	if v.fixes[0].Checker != "perf" || !slices.Equal(v.fixes[0].IDs, []string{"a", "b"}) ||
		len(v.fixes[0].Findings) != 2 || !v.fixes[0].SafeOnly {
		t.Fatal(v.fixes[0])
	}
	v.expect("Applying 2 safe perf fixes...")
	v.keys("F", "q")
	if v.c.cleanedUp || len(v.fixes) != 1 {
		t.Fatal("keys reached a busy browser")
	}
	v.finishFix(object_{"applied": []any{"a"}, "failed": []any{object_{"id": "b", "reason": "stale"}}})
	v.expect("Applied 1 safe fix (1 failed): stale.")
	v.keys("F")
	if !slices.Equal(v.fixes[1].IDs, []string{"b"}) {
		t.Fatal(v.fixes[1])
	}
	v.finishFix(object_{"applied": []any{"b"}})
	v.keys("q")
	v.left(0)
}

func TestUnsafeConfirmation(t *testing.T) {
	report := performance(testFinding("abc", "safe", "safe"))
	report["reliability"] = object_{"findings": []any{testFinding("abc", "review", "unsafe")}}
	v := newView(t, report, options{})
	v.keys("3", "j", "f")
	v.expect("press y to apply")
	if len(v.fixes) != 0 {
		t.Fatal("applied without confirmation")
	}
	v.keys("y")
	if v.fixes[0].Checker != "rel" || len(v.fixes[0].Findings) != 1 || v.fixes[0].SafeOnly {
		t.Fatal(v.fixes[0])
	}
	v.finishFix(object_{"applied": []any{object_{"id": "abc"}}})
	v.expect("Fixed #abc.")
	v.keys("k", "f")
	if v.fixes[1].Checker != "perf" || !v.fixes[1].SafeOnly {
		t.Fatal(v.fixes[1])
	}
	v.finishFix(object_{"applied": []any{}})
	v.expect("Fix #abc failed: no applied fix reported")
}

func TestConfirmationCancels(t *testing.T) {
	v := newView(t, performance(testFinding("a", "review", "unsafe")), options{})
	v.keys("f", "n")
	v.expect("Cancelled.")
	v.keys("f")
	v.screen.columns = 10
	v.c.resized()
	v.keys("y")
	v.screen.columns = 180
	v.c.resized()
	if len(v.fixes) != 0 || v.c.state.confirmUnsafeID != "" {
		t.Fatal("a hidden confirmation was kept")
	}
}

func TestHiddenSafeFixesAreNeverApplied(t *testing.T) {
	v := newView(t, performance(testFinding("a", "hidden", "safe"), testFinding("b", "visible", "unsafe")), options{})
	v.keys("?", "F", "?", "/", "visible🏠", "backspace", "return", "F")
	v.expect("No safe fixes in current view")
	if len(v.fixes) != 0 {
		t.Fatal(v.fixes)
	}
}

func TestCtrlCStopsARescanAtOnce(t *testing.T) {
	for _, windows := range []bool{false, true} {
		v := newView(t, performance(), options{windows: windows})
		v.keys("r", "ctrl+c")
		v.left(130)
		if v.scans[0].stopped != 1 || v.screen.restored != 1 {
			t.Fatal(v.scans[0].stopped, v.screen.restored)
		}
		frames := len(v.screen.frames)
		v.pump()
		v.c.keypress(keypress{text: "r", pressed: key{name: "r"}})
		if len(v.screen.frames) != frames || len(v.scans) != 1 {
			t.Fatal("drew after leaving")
		}
	}
}

func TestStartedFixIsWaitedForOnWindows(t *testing.T) {
	report := performance(testFinding("a", "first", "safe"))
	report["reliability"] = object_{"findings": []any{testFinding("b", "second", "safe")}}
	for _, leaveBy := range []string{"the fix ends", "a second Ctrl+C", "the wait ends"} {
		t.Run(leaveBy, func(t *testing.T) {
			v := newView(t, report, options{windows: true})
			v.keys("3", "F", "ctrl+c")
			v.expect("Finishing the current fix. Press Ctrl+C again to stop it now.")
			v.c.disconnected()
			v.c.disconnected()
			if v.c.cleanedUp || v.processes[0].stopped != 0 || v.waits[0] != 30*time.Second {
				t.Fatal("did not wait for the fix")
			}
			stopped := 1
			switch leaveBy {
			case "the fix ends":
				stopped = 0
				v.finishFix(object_{"applied": []any{"a"}})
			case "a second Ctrl+C":
				v.keys("ctrl+c")
			default:
				go v.timeout()
				v.pump()
			}
			v.left(130)
			if v.processes[0].stopped != stopped || len(v.fixes) != 1 {
				t.Fatal("stopped", v.processes[0].stopped, "batches", len(v.fixes))
			}
		})
	}
	v := newView(t, report, options{})
	v.keys("F", "ctrl+c")
	v.left(130)
	if v.processes[0].stopped != 1 {
		t.Fatal("POSIX stops the fix, which finishes its writes itself")
	}
}

func TestExitCodes(t *testing.T) {
	cases := []struct {
		name  string
		code  int
		leave func(*view)
		want  int
	}{
		{"q", 1, func(v *view) { v.keys("q") }, 1},
		{"disconnect", 1, func(v *view) { v.c.disconnected() }, 1},
		{"disconnect while busy", 0, func(v *view) { v.keys("r"); v.c.disconnected() }, 130},
		{"terminate", 0, func(v *view) { v.c.finish(terminatedExitCode) }, 143},
		{"escape closes the detail, then leaves", 1, func(v *view) { v.keys("escape", "escape") }, 1},
		{"q on a tiny screen", 1, func(v *view) { v.screen.columns = 10; v.keys("j", "q") }, 1},
	}
	for _, item := range cases {
		v := newView(t, performance(testFinding("a", "x", "safe")), options{code: item.code})
		item.leave(v)
		if !v.c.cleanedUp || v.c.exitCode != item.want {
			t.Errorf("%s: left=%v code=%d", item.name, v.c.cleanedUp, v.c.exitCode)
		}
	}
}

func TestHelpScrollsOnItsOwn(t *testing.T) {
	v := newView(t, performance(testFinding("a", "first", "safe"), testFinding("b", "second", "safe")),
		options{rows: 8})
	for _, step := range []struct{ key, shown string }{
		{"?", "Shortcuts 1–5/"}, {"j", "Shortcuts 2–6/"}, {"pagedown", "Shortcuts 7–11/"}, {"pageup", "Shortcuts 2–6/"},
		{"up", "Shortcuts 1–5/"}, {"end", "–17/17"}, {"home", "Shortcuts 1–5/"}, {"down", "Shortcuts 2–6/"},
		{"k", "Shortcuts 1–5/"}, {"G", "–17/17"}, {"f", "–17/17"},
	} {
		v.keys(step.key)
		v.expect(step.shown)
	}
	v.keys("escape", "?")
	v.expect("Shortcuts 1–5/")
}

func TestSourcePreviewIsReadOncePerScan(t *testing.T) {
	file := filepath.Join(t.TempDir(), "source.ts")
	write := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("first\r\n")
	report := performance(object_{"ruleId": "example", "id": "a", "file": file, "line": 1})
	v := newView(t, report, options{})
	v.expect("▶ 1 │ first")
	write("changed\n")
	v.screen.columns--
	v.c.resized()
	v.expect("▶ 1 │ first")
	v.keys("r")
	v.finishScan(report, 0, "")
	v.keys("j", "l")
	v.expect("▶ 1 │ changed")
}

func TestSlowOutputCoalescesNavigationAndPausesSelectionCommands(t *testing.T) {
	v := newView(t, performance(testFinding("a", "first", "safe"), testFinding("b", "second", "safe")), options{})
	initial := len(v.screen.frames)
	v.c.resized()
	v.screen.stalled = true
	v.screen.columns--
	v.c.resized()
	// The unseen group header would synchronously produce a "Select a finding" message.
	v.keys("k", "o", "y")
	if v.c.state.statusMessage != "" {
		t.Fatalf("acted on an unseen group: %s", v.c.state.statusMessage)
	}
	v.keys("j", "j", "f", "F")
	if len(v.fixes) != 0 || len(v.screen.frames) != initial+1 {
		t.Fatal(len(v.fixes), len(v.screen.frames)-initial)
	}
	v.screen.stalled = false
	go v.screen.drain()
	v.pump()
	if len(v.screen.frames) != initial+2 {
		t.Fatal("no frame after the drain")
	}
	v.keys("y")
	v.pump()
	v.expect("✓ Copied #b to clipboard.")
}

func TestEditorAndClipboard(t *testing.T) {
	file := filepath.Join(t.TempDir(), "edit.ts")
	if err := os.WriteFile(file, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := testFinding("a", "edit", "safe")
	target["file"] = file
	v := newView(t, performance(target), options{})
	v.succeeds = false
	v.keys("o")
	v.pump()
	v.expect("Could not open")
	v.keys("y")
	v.pump()
	v.expect("Could not copy to clipboard.")
	v.succeeds = true
	v.keys("y")
	v.pump()
	v.expect("✓ Copied #a to clipboard.")
	v.keys("o")
	v.pump()
	v.expect("in editor.")
	if v.opened[0] != file || !strings.Contains(v.copied[0], "```diff") {
		t.Fatal(v.opened, v.copied)
	}
	// A result that arrives after another action keeps quiet.
	v.keys("o", "/")
	previous := v.frame()
	v.pump()
	if v.frame() != previous {
		t.Fatal("a late editor result overwrote the screen")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	v.keys("escape", "o")
	v.expect("File not found: ")
}

func TestRescanFollowsTheSelectedFinding(t *testing.T) {
	findings := []object_{}
	for index := range 120 {
		item := testFinding(formatNumber(float64(index)), "item", "safe")
		item["line"] = index + 1
		findings = append(findings, item)
	}
	v := newView(t, performance(findings...), options{})
	v.keys("3", "G", "k", "r")
	v.expect("Rescanning...")
	v.finishScan(performance(findings[35:]...), 0, "")
	v.expect("84/85")
	v.keys("f")
	if v.fixes[0].IDs[0] != "118" {
		t.Fatal(v.fixes[0].IDs)
	}
}

func TestRescanRefreshesRowsWithUnchangedIDs(t *testing.T) {
	first := testFinding("a", "still fixable", "safe")
	browser := newView(t, performance(first, testFinding("b", "old message", "safe")), options{})
	browser.keys("3", "G", "r")
	updated := testFinding("b", "now manual", "safe")
	delete(updated, "fix")
	browser.finishScan(performance(first, updated), 0, "")
	browser.expect("#b")
	browser.expect("now manual")
	if strings.Contains(browser.frame(), "old message") {
		t.Fatal("rescan retained the previous message")
	}
	browser.keys("x", "2", "1", "3")
	browser.expect("1/1")
	browser.expect("still fixable")
	browser.keys("F")
	if len(browser.fixes) != 1 || !slices.Equal(browser.fixes[0].IDs, []string{"a"}) {
		t.Fatal("unexpected bulk selection after rescan", browser.fixes)
	}
	browser.finishFix(object_{"applied": []string{"a"}})
}

func TestIncompleteAndInvalidScansPauseFixes(t *testing.T) {
	v := newView(t, performance(testFinding("a", "kept finding", "safe")), options{code: 2})
	for _, pressed := range []string{"f", "F"} {
		v.keys(pressed)
		v.expect("Fixes paused")
	}
	v.keys("r")
	v.finishScan(object_{}, 0, " the scan broke\nmore")
	v.expect("Rescan failed: the scan broke. Showing previous scan.")
	v.expect("kept finding")
	v.keys("f")
	v.expect("Fixes paused")
	v.keys("r")
	v.finishScan(performance(testFinding("a", "kept finding", "safe")), 2, "")
	v.expect("Rescan incomplete.")
	v.keys("r")
	v.finishScan(performance(), 0, "")
	v.expect("Rescan complete.")
	v.keys("q")
	v.left(0)

	empty := newView(t, performance(), options{code: 2})
	empty.expect("Check coverage")
	empty.keys("r")
	empty.finishScan(performance(), 0, "")
	empty.expect("project is clean")
	empty.keys("r")
	empty.finishScan(object_{}, 0, "")
	empty.expect("Check coverage")
	empty.keys("/", "escape")
	empty.expect("Rescan failed. Showing previous scan.")
	empty.expect("Check coverage")
	empty.keys("q")
	empty.left(2)
}

func TestFailedScanWarningsSurviveExistingCoverageAndRepeatedFailures(t *testing.T) {
	report := performance()
	report["accessibility"] = nil
	report["_coverage"] = object_{"accessibility": object_{"status": "not-applicable"}}
	browser := newView(t, report, options{code: 2})
	browser.expect("Coverage: Scan incomplete (exit 2) (+1 more)")
	for range 2 {
		browser.keys("r")
		browser.finishScan(object_{}, 2, "invalid report")
		browser.keys("/", "escape")
		browser.expect("Coverage: Rescan failed. Showing previous scan. (+2 more)")
	}
	want := []string{"Rescan failed. Showing previous scan.", "Scan incomplete (exit 2)", "accessibility not-applicable"}
	if !slices.Equal(browser.c.state.coverage, want) {
		t.Errorf("coverage %q, want %q", browser.c.state.coverage, want)
	}
	browser.keys("r")
	browser.finishScan(report, 0, "")
	browser.keys("/", "escape")
	browser.expect("Coverage: accessibility not-applicable")
}

func TestFixArgumentsAndResults(t *testing.T) {
	config := "-project.json"
	project := ProjectOptions{Directory: "dir", Values: lwconfig.CheckValues{Config: &config, IncludeContextual: true}}
	whole := []string{"dir", "--only", "perf", "--id", "a,b", "--json", "--config=-project.json", "--include-contextual"}
	if got := buildFixArgs("perf", []string{"a", "b"}, project); !slices.Equal(got, whole) {
		t.Errorf("whole project: %q", got)
	}
	scoped := []string{"dir", "--only", "perf", "--id", "a,b", "--json", "--config=-project.json",
		"--include-contextual"}
	since := "main"
	for name, values := range map[string]lwconfig.CheckValues{
		"--staged":                     {Staged: true},
		"--uncommitted":                {Uncommitted: true},
		"--changed-since main":         {ChangedSince: &since},
		"--workspace a --workspace=-b": {Workspace: []string{"a", "-b"}},
	} {
		values.Config, values.IncludeContextual = &config, true
		selection := ProjectOptions{Directory: "dir", Values: values}
		want := append(slices.Clone(scoped), strings.Fields(name)...)
		if got := buildFixArgs("perf", []string{"a", "b"}, selection); !slices.Equal(got, want) {
			t.Errorf("%s: %q", name, got)
		}
	}

	report := `{"applied":["a","unrequested"],"alreadyApplied":["b",{"id":"c"}]}`
	ids := []string{"a", "b", "c", "d"}
	if fixed, _ := readFixResult(report, ids); len(fixed) != 3 || !fixed["c"] {
		t.Error(fixed)
	}
	for _, none := range []string{"not JSON", `{"applied":["a"],"dryRun":true}`, `[]`} {
		if fixed, _ := readFixResult(none, ids); len(fixed) != 0 {
			t.Error(none, fixed)
		}
	}
	batches := []*Finding{}
	for index := range maxIDsPerBatch + 1 {
		batches = append(batches, &Finding{CheckerShort: "perf", ID: formatNumber(float64(index))})
	}
	if got := fixBatches(batches); len(got) != 2 || len(got[0].ids) != maxIDsPerBatch || len(got[1].ids) != 1 {
		t.Error(got)
	}
}

func TestEngineChildEnvironment(t *testing.T) {
	t.Setenv(safeOnlyVariable, "1")
	t.Setenv("DATABASE_URL", "secret")
	for _, safeOnly := range []bool{false, true} {
		entries := childEnvironment(safeOnly)
		if !slices.Contains(entries, groupVariable+"=1") || slices.Contains(entries, safeOnlyVariable+"=1") != safeOnly ||
			slices.ContainsFunc(entries, func(entry string) bool { return strings.HasPrefix(entry, "DATABASE_URL=") }) {
			t.Error("environment of safeOnly", safeOnly)
		}
	}
}

func TestEditorURI(t *testing.T) {
	line, column := 3.0, 7.0
	cursor := func(name string) string {
		if name == "TERM_PROGRAM" {
			return "Cursor"
		}
		return ""
	}
	if got := editorURI(`C:\a b\#x.ts`, &line, &column, cursor, true); got != "cursor://file/C:/a%20b/%23x.ts:3:7" {
		t.Error(got)
	}
	if got := editorURI(`/a\b.ts`, &line, &column, cursor, false); got != "cursor://file/a%5Cb.ts:3:7" {
		t.Error(got)
	}
	if got := editorURI("/a/b.ts", nil, &column, func(string) string { return "" }, false); got != "vscode://file/a/b.ts" {
		t.Error(got)
	}
}
