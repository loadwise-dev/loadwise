package tui

// check-tui.test.ts and tui-{text,keyboard,report,state,tree-navigation}.test.ts.

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func report(t *testing.T, value string) *Report {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseReport(value, ".", cwd)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

const sample = `{"performance":{"findings":[
{"ruleId":"missing-index","id":"perf1","level":"warn","file":"src/db.ts","line":12,"message":"Add index on user_id"},
{"ruleId":"missing-index","id":"perf2","level":"warn","file":"src/orders.ts","line":44,"message":"Add index on user_id"}]},
"security":{"findings":[{"ruleId":"sql-injection","id":"sec1","level":"error","file":"src/api.ts","line":7,
"message":"Unsafe SQL \u001b]52;c;evil\u0007 query","fixable":true,"fix":{"safety":"unsafe","requiresReview":true,
"changes":[{"file":"src/api.ts","line":7,"before":"db.query(raw)","after":"db.query(safe)"}],
"note":"Verify parameter order."}}]},
"_coverage":{"accessibility":{"status":"not-applicable","reason":"no-frontend-sources"}}}`

var sequences = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

func plain(frame string) string { return sequences.ReplaceAllString(frame, "") }

func frameOf(s *state, cols, rows int, color bool) string {
	return renderFrame(s, buildVisibleRows(s), frameOptions{cols: cols, rows: rows, color: color})
}

func expectText(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %q", want, text)
		}
	}
}

func apply(s *state, actions ...action) *state {
	for _, act := range actions {
		s = applyAction(s, act, 20, nil)
	}
	return s
}

func do(kind actionType) action { return action{kind: kind} }
func move(delta int) action     { return action{kind: actionMove, delta: delta} }
func mode(name string) action   { return action{kind: actionSetMode, text: name} }
func query(text string) action  { return action{kind: actionSetQuery, text: text} }
func selectedID(s *state) string {
	if finding := findingAt(buildVisibleRows(s), s.cursor); finding != nil {
		return finding.ID
	}
	return ""
}

func firstDetail(t *testing.T, value string) *state {
	t.Helper()
	return apply(newState("p", report(t, value), ""), do(actionToggle), move(1), do(actionToggle))
}

func TestReportKeepsFindingsCoverageAndDiffs(t *testing.T) {
	parsed := report(t, sample)
	first := parsed.Findings[0]
	if len(parsed.Findings) != 3 || parsed.Ran != 2 || parsed.Selected != 2 || len(parsed.Coverage) != 1 ||
		first.ID != "sec1" || first.FixSafety != safetyUnsafe {
		t.Fatal(parsed)
	}
	expectText(t, first.FixDiff, "- db.query(raw)\n+ db.query(safe)", "Verify parameter order.")
}

func TestReportValidationAndCoverage(t *testing.T) {
	for _, invalid := range []string{"[]", "{}", `{"performance":{}}`, `{"performance":{"findings":[false]}}`,
		`{"reliability":{"findings":[{"ruleId":" "}]}}`, `{"reliability":{"findings":[{"ruleId":3}]}}`,
		`{"performance":{"findings":[],"skippedFiles":-1}}`, `{"performance":{"findings":[],"skippedFiles":"0"}}`,
		`{"performance":{"findings":[]},"_coverage":null}`, `{"performance":null,"_coverage":{"performance":{}}}`} {
		if _, err := ParseReport(invalid, ".", "/"); err == nil {
			t.Error("accepted", invalid)
		}
	}
	for value, coverage := range map[string][]string{
		`{"performance":null}`: {"performance incomplete: no report"},
		`{"performance":null,"_coverage":{"performance":{"status":"incomplete","reason":"timed out","exitCode":2}}}`: {
			"performance incomplete: timed out (exit 2)"},
		`{"performance":{"findings":[],"skippedFiles":2}}`:    {"performance skipped 2 files"},
		`{"performance":{"findings":[],"skippedFiles":[{}]}}`: {"performance skipped 1 file"},
		`{"performance":{"findings":[],"skippedFiles":0}}`:    {},
	} {
		parsed := report(t, value)
		if !slices.Equal(parsed.Coverage, coverage) {
			t.Error(value, parsed.Coverage)
		}
		frame := frameOf(newState("p", parsed, ""), 80, 12, false)
		if strings.Contains(frame, "project is clean") != (len(coverage) == 0) {
			t.Error(value, frame)
		}
	}
}

func TestIncompleteCoverageAppearsBeforeNotApplicableCheckers(t *testing.T) {
	parsed := report(t, `{"performance":{"findings":[],"skippedFiles":1},"reliability":null,"accessibility":null,
		"_coverage":{"accessibility":{"status":"not-applicable","reason":"no-frontend-sources"},
		"reliability":{"status":"incomplete","exitCode":2}}}`)
	want := []string{"reliability incomplete (exit 2)", "performance skipped 1 file", "accessibility not-applicable: no-frontend-sources"}
	if !slices.Equal(parsed.Coverage, want) || parsed.Ran != 1 || parsed.Selected != 3 {
		t.Fatalf("coverage %q, ran %d of %d", parsed.Coverage, parsed.Ran, parsed.Selected)
	}
	frame := frameOf(newState("p", parsed, ""), 100, 12, false)
	expectText(t, frame, "Coverage: reliability incomplete (exit 2) (+2 more)", "Check coverage")
}

func TestOnlyWellFormedSafeChangesAreBulkEligible(t *testing.T) {
	change := `{"file":"foo.ts","line":1,"before":"foo","after":"bar"}`
	for fix, want := range map[string]string{
		``:                                    safetyNone,
		`,"fix":{"changes":[` + change + `]}`: safetyUnsafe,
		`,"fix":{"safety":"safe","requiresReview":true,"changes":[` + change + `]}`:                        safetyUnsafe,
		`,"fix":{"safety":"safe","requiresExplicitSelection":true,"changes":[` + change + `]}`:             safetyUnsafe,
		`,"fix":{"safety":"safe","changes":[` + change + `]}`:                                              safetySafe,
		`,"fixable":false,"fix":{"safety":"safe","changes":[` + change + `]}`:                              safetyNone,
		`,"fix":{"safety":"safe","requiresReview":"true","changes":[` + change + `]}`:                      safetyNone,
		`,"fix":{"safety":"safe","requiresExplicitSelection":1,"changes":[` + change + `]}`:                safetyNone,
		`,"fix":{"safety":"safe","changes":[{"file":42,"line":1,"before":"a","after":"b"}]}`:               safetyNone,
		`,"fix":{"safety":"safe","changes":[{"file":"foo.ts","line":-1,"before":"a","after":"b"}]}`:        safetyNone,
		`,"fix":{"safety":"safe","changes":[` + change + `,{"file":" ","line":1,"before":"","after":""}]}`: safetyNone,
	} {
		parsed := report(t, `{"performance":{"findings":[{"ruleId":"r","id":1,"file":"foo.ts"`+fix+`}]}}`)
		if got := parsed.Findings[0].FixSafety; got != want {
			t.Error(fix, got)
		}
	}
}

func TestFindingPathsFromTheProjectOrTheWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "proj", "src", "a.ts")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseReport(`{"performance":{"findings":[{"ruleId":"r","file":"src/a.ts"},
		{"ruleId":"r","file":"proj/src/a.ts"}]}}`, "proj", root)
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range parsed.Findings {
		if finding.AbsPath != target {
			t.Error(finding.AbsPath)
		}
	}
}

func TestGroupingFiltersAndViews(t *testing.T) {
	s := newState("p", report(t, sample), "")
	rows := buildVisibleRows(s)
	if len(rows) != 2 || rows[0].group.label != "security/sql-injection" {
		t.Fatal(rows)
	}
	s = apply(s, do(actionToggle), move(1), do(actionToggle))
	if !s.detailOpen || selectedID(s) != "sec1" {
		t.Fatal(selectedID(s))
	}
	s = apply(s, do(actionCycleMode))
	if s.mode != modeFile || len(buildVisibleRows(s)) != 4 || selectedID(s) != "sec1" {
		t.Fatal(s.mode, selectedID(s))
	}
	s = apply(s, do(actionCycleMode), do(actionToggleFixable))
	if s.mode != modeFlat || len(buildVisibleRows(s)) != 1 || len(buildVisibleRows(apply(s, query("nothing")))) != 0 {
		t.Fatal("flat filters")
	}
	s = apply(s, mode(modeFile), query("orders"), do(actionToggleFixable), do(actionResetFilters))
	if s.query != "" || s.fixableOnly {
		t.Fatal("not reset")
	}
	if back := apply(s, action{kind: actionCycleMode, delta: -1}); back.mode != modeRule {
		t.Fatal(back.mode)
	}
	help := apply(s, do(actionToggleHelp))
	help.helpOffset = 9
	if reopened := apply(help, do(actionToggleHelp), do(actionToggleHelp)); reopened.helpOffset != 0 {
		t.Fatal("help kept its page")
	}
	searched := apply(newState("p", report(t, sample), ""), query("ADD INDEX"), move(1))
	if same := apply(searched, query(" add index ")); same.cursor != searched.cursor {
		t.Fatal("an equivalent search moved the cursor")
	}
}

func TestExpandingAllKeepsTheSelection(t *testing.T) {
	s := apply(newState("p", report(t, sample), ""), do(actionBottom), do(actionToggle), move(1))
	selected := selectedID(s)
	s = applyAction(s, do(actionExpandAll), 2, nil)
	if selectedID(s) != selected || s.cursor < s.scrollTop || s.cursor >= s.scrollTop+2 {
		t.Fatal(selectedID(s), s.cursor, s.scrollTop)
	}
	s = applyAction(s, do(actionCollapseAll), 2, nil)
	rows := buildVisibleRows(s)
	if rows[s.cursor].group == nil || rows[s.cursor].group.label != "performance/missing-index" {
		t.Fatal(rows[s.cursor])
	}
}

func TestFileGroupsSortByNumbers(t *testing.T) {
	s := apply(newState("p", report(t, `{"performance":{"findings":[{"ruleId":"slow","id":"global"},
		{"ruleId":"slow","id":"later","file":"Project","line":10},
		{"ruleId":"slow","id":"second","file":"Project","line":2,"column":10},
		{"ruleId":"slow","id":"first","file":"Project","line":2,"column":3}]}}`), ""), mode(modeFile))
	if len(buildVisibleRows(s)) != 2 {
		t.Fatal("the project group and a file named Project are one")
	}
	ids := []string{}
	for _, at := range buildVisibleRows(apply(s, do(actionToggle))) {
		if at.finding != nil {
			ids = append(ids, at.finding.ID)
		}
	}
	if !slices.Equal(ids, []string{"first", "second", "later"}) {
		t.Fatal(ids)
	}
}

func TestMarkingFixedByChecker(t *testing.T) {
	findings := `{"findings":[{"ruleId":"rule","id":"a123"},{"ruleId":"other","id":"b456"}]}`
	s := apply(newState("p", report(t, `{"performance":`+findings+`,"reliability":`+findings+`}`), ""), query("#a123"))
	if len(buildVisibleRows(s)) != 2 {
		t.Fatal("search by id")
	}
	mark := action{kind: actionMarkFixed, text: "perf", ids: map[string]bool{"a123": true, "b456": true}}
	fixed := apply(s, mark)
	repeated := apply(fixed, mark)
	if fixed.counts.fixed != 2 || repeated.counts != fixed.counts || &repeated.findings[0] != &fixed.findings[0] ||
		s.counts.fixed != 0 || s.findings[0].Fixed {
		t.Fatal(fixed.counts, s.counts)
	}
	for _, finding := range fixed.findings {
		if finding.Fixed != (finding.Pillar == "performance") {
			t.Fatal(finding)
		}
	}
	applied := apply(fixed, action{kind: actionSetStatus, text: "Applied 2 fixes."})
	expectText(t, frameOf(applied, 90, 15, false), "Applied 2 fixes.", `"#a123"`)
}

func TestFixableOnlyKeepsTheSelectionThroughFixes(t *testing.T) {
	change := `"fix":{"safety":"safe","changes":[{"file":"a","line":1,"before":"a","after":"b"}]}`
	s := apply(newState("p", report(t, `{"performance":{"findings":[{"ruleId":"r","id":"0",`+change+`},
		{"ruleId":"r","id":"1",`+change+`}]}}`), ""), mode(modeFlat), do(actionToggleFixable), move(1))
	mark := func(id string) action {
		return action{kind: actionMarkFixed, text: "perf", ids: map[string]bool{id: true}}
	}
	s = apply(s, mark("0"))
	if selectedID(s) != "1" || s.counts.fixable != 1 {
		t.Fatal(selectedID(s), s.counts)
	}
	s = apply(s, mark("1"))
	if s.cursor != 0 || len(buildVisibleRows(s)) != 0 {
		t.Fatal(s.cursor)
	}
}

func TestNavigationInTreesAndLargeReports(t *testing.T) {
	findings := []string{}
	for index := range 5000 {
		findings = append(findings, `{"ruleId":"slow","id":"`+formatNumber(float64(index))+`","line":`+
			formatNumber(float64(index))+`,"file":"a.ts"}`)
	}
	s := newState("p", report(t, `{"performance":{"findings":[`+strings.Join(findings, ",")+`]}}`), "")
	prepared := prepareRows(s)
	collapsed := prepared(s.expandedGroups)
	open := prepared(newGroups(collapsed[0].group.key))
	if len(open) != 5001 || collapsed[0].group.expanded || len(collapsed) != 1 {
		t.Fatal(len(open))
	}
	files := applyAction(apply(s, mode(modeFile)), do(actionToggle), 8, nil)
	files = applyAction(files, do(actionBottom), 8, nil)
	if selectedID(files) != "4999" || files.scrollTop > files.cursor || files.cursor >= files.scrollTop+8 {
		t.Fatal(selectedID(files), files.cursor, files.scrollTop)
	}
	for _, name := range []string{modeRule, modeFile} {
		tree := apply(newState("p", report(t, sample), ""), mode(name))
		expanded := applyAction(tree, do(actionExpandOrDetail), 1, nil)
		child := applyAction(expanded, do(actionExpandOrDetail), 1, nil)
		if expanded.cursor != 0 || child.cursor != 1 || child.scrollTop != 1 || child.detailOpen {
			t.Fatal(name, expanded.cursor, child.cursor)
		}
		parent := applyAction(child, do(actionCollapseOrParent), 1, nil)
		if parent.cursor != 0 || len(buildVisibleRows(applyAction(parent, do(actionCollapseOrParent), 1, nil))) != len(buildVisibleRows(tree)) {
			t.Fatal(name, "left")
		}
	}
	flat := apply(newState("p", report(t, sample), ""), mode(modeFlat), do(actionBottom), do(actionExpandOrDetail),
		action{kind: actionScrollDetail, delta: 2})
	closed := apply(flat, do(actionCollapseOrParent))
	if !flat.detailOpen || closed.detailOpen || closed.cursor != flat.cursor || closed.detailScroll != 0 {
		t.Fatal("left in flat view")
	}
	next := applyAction(newState("p", report(t, sample), ""), action{kind: actionJumpFinding, delta: 1}, 1, nil)
	if selectedID(next) != "sec1" || next.scrollTop != next.cursor || len(next.expandedGroups.keys) != 1 {
		t.Fatal(selectedID(next))
	}
	second := applyAction(next, action{kind: actionJumpFinding, delta: 1}, 1, nil)
	last := applyAction(second, action{kind: actionJumpFinding, delta: 1}, 1, nil)
	if selectedID(last) != "perf2" || len(last.expandedGroups.keys) != 2 {
		t.Fatal(selectedID(last))
	}
	empty := apply(next, query("nothing"), action{kind: actionJumpFinding, delta: -1})
	if empty.cursor != 0 {
		t.Fatal(empty.cursor)
	}
}

func TestFrames(t *testing.T) {
	s := apply(firstDetail(t, sample), action{kind: actionRequestUnsafeConfirm, text: "sec1"})
	frame := frameOf(s, 100, 20, false)
	expectText(t, frame, "Suggested fix:", "- db.query(raw)", "+ db.query(safe)", "press y to apply")
	if strings.Contains(frame, "\x1b]52") || !strings.HasPrefix(frame, "\x1b[?2026h\x1b[H") ||
		!strings.HasSuffix(frame, "\x1b[?2026l") || strings.Count(frame, "\n") != 19 {
		t.Error(frame)
	}
	manual := apply(newState("p", report(t, sample), ""), move(1), do(actionToggle), move(1), do(actionToggle))
	frame = frameOf(manual, 100, 20, false)
	expectText(t, frame, "Manual fix · no automatic fix", "o open   y copy")
	if strings.Contains(frame, "f fix") {
		t.Error("offers a fix")
	}
}

func TestLayoutNeverOverflows(t *testing.T) {
	message := strings.Repeat("表格\t👩🏽‍💻 cafe\u0301 ", 24)
	s := firstDetail(t, `{"performance":{"findings":[{"ruleId":"repeated-work","file":"src/報告.ts","line":4,
		"message":`+string(mustJSON(message))+`}]}}`)
	rows := buildVisibleRows(s)
	for _, color := range []bool{false, true} {
		for _, size := range [][2]int{{8, 2}, {20, 4}, {20, 6}, {32, 8}, {42, 14}, {100, 24}, {154, 38}} {
			frame := renderFrame(s, rows, frameOptions{cols: size[0], rows: size[1], color: color})
			lines := strings.Split(plain(frame), "\n")
			if len(lines) != size[1] || strings.Contains(frame, "\t") {
				t.Fatal(size, len(lines))
			}
			selected := false
			for _, line := range lines {
				selected = selected || strings.HasPrefix(line, "▌")
				if cellWidth(line) > size[0] {
					t.Fatal("overflow", size, line)
				}
			}
			if canRenderFrame(size[0], size[1]) && !selected {
				t.Fatal("selection is hidden", size)
			}
			if size[0] == 32 {
				expectText(t, frame, "[/] 1-1/")
			}
		}
	}
}

func TestDetailPane(t *testing.T) {
	prefix := strings.Repeat("same text ", 6)
	long := firstDetail(t, `{"performance":{"findings":[{"ruleId":"slow","id":"c","fix":{"safety":"unsafe",
		"changes":[{"file":"index.ts","line":1,"before":"`+prefix+`oldSuffix","after":"`+prefix+`newSuffix"}]}}]}}`)
	expectText(t, frameOf(long, 48, 36, true), "oldSuffix", "newSuffix")

	lines := []string{}
	for index := range 12 {
		lines = append(lines, "Message line "+formatNumber(float64(index+1)))
	}
	s := firstDetail(t, `{"performance":{"findings":[{"ruleId":"long","message":`+
		string(mustJSON(strings.Join(lines, "\n")))+`}]}}`)
	bottom := apply(s, action{kind: actionScrollDetail, delta: 99})
	expectText(t, frameOf(bottom, 100, 14, true), "Message line 12")
	up := apply(bottom, action{kind: actionScrollDetail, delta: -1})
	if strings.Contains(frameOf(up, 100, 14, true), "Message line 12") {
		t.Error("overscroll was kept")
	}
	frameOf(up, 100, 48, true)
	if up.detailScroll != 0 {
		t.Error(up.detailScroll)
	}
}

func TestDetailShortcutsFollowTerminalHeight(t *testing.T) {
	browser := newView(t, performance(testFinding("first", "message", "safe")), options{rows: 7})
	checkShortFrame := func() {
		t.Helper()
		for _, hidden := range []string{"Esc back", "Enter details", "Detail & Suggested Fix"} {
			if strings.Contains(browser.frame(), hidden) {
				t.Fatalf("seven-row terminal showed %q", hidden)
			}
		}
	}
	checkShortFrame()
	browser.screen.rows = 8
	browser.c.resized()
	browser.expect("Esc back")
	browser.expect("Detail & Suggested Fix")
	browser.keys("escape")
	if browser.c.cleanedUp || browser.c.state.detailOpen {
		t.Fatal("Escape should close only the visible detail pane")
	}
	browser.expect("Enter details")
	browser.screen.rows = 7
	browser.c.resized()
	checkShortFrame()
}

func TestNarrowScreensAndHelp(t *testing.T) {
	s := apply(newState("p", report(t, `{"performance":{"findings":[{"ruleId":"slow",
		"file":"packages/project/src/feature/db.ts","line":123,"id":"long-finding-id"}]}}`), ""), mode(modeFlat))
	expectText(t, plain(frameOf(s, 28, 7, true)), "[flat]", "db.ts:123")
	if !regexp.MustCompile(`db\.ts:123.*slow`).MatchString(plain(frameOf(s, 48, 7, true))) {
		t.Error("no rule")
	}
	search := *s
	search.searchActive, search.query = true, "very long path ending in 結果"
	expectText(t, plain(renderFrame(&search, nil, frameOptions{cols: 28, rows: 7, color: true})), "…", "結果▌")
	help := *s
	help.helpOpen, help.helpOffset = true, lastRow
	expectText(t, plain(frameOf(&help, 28, 7, true)), "Ctrl+C abort")
	if help.helpOffset <= 0 || help.helpOffset >= 100 {
		t.Error(help.helpOffset)
	}
	for _, cols := range []int{20, 28, 48, 90} {
		for _, line := range strings.Split(plain(frameOf(&help, cols, 80, true)), "\n") {
			if cellWidth(line) > cols {
				t.Error(cols, line)
			}
		}
	}
	tall := apply(help1(t), mode(modeFlat), do(actionBottom), do(actionToggle))
	frameOf(tall, 100, 20, true)
	listHeight, _ := layoutHeights(20, true)
	if tall.scrollTop+listHeight != 16 {
		t.Error("low selection left the view", tall.scrollTop)
	}
	opened := frameOf(apply(tall, do(actionToggleHelp)), 100, 20, true)
	expectText(t, plain(opened), "Toggle help")
	if strings.Contains(opened, "Detail & Suggested Fix") {
		t.Error("help shares the body")
	}
}

func help1(t *testing.T) *state {
	findings := []string{}
	for index := range 16 {
		findings = append(findings, `{"ruleId":"slow","id":`+formatNumber(float64(index))+`}`)
	}
	return newState("p", report(t, `{"performance":{"findings":[`+strings.Join(findings, ",")+`]}}`), "")
}

func TestRecipeSourceContextAndClipboard(t *testing.T) {
	s := firstDetail(t, `{"maintainability":{"findings":[{"ruleId":"unused-export","id":"r1","level":"warn",
		"file":"src/types.ts","line":3,"message":"Unused type export","suggestedRecipe":"verified-private-types"}]}}`)
	snippet := []string{"  2 │ const x = 1;", "▶ 3 │ export type Foo = string;", `  4 │ const y: Foo = "a";`}
	frame := renderFrame(s, buildVisibleRows(s), frameOptions{cols: 110, rows: 22,
		snippet: func(*Finding) []string { return snippet }})
	expectText(t, frame, "[Recipe: npx loadwise fix --all --recipe verified-private-types --dry-run]",
		"0 fixable · 1 recipe · 0 manual", "[recipe]", "Source context:", snippet[1])
	expectText(t, formatFindingForClipboard(s.findings[0], snippet), "maintainability/unused-export",
		"npx loadwise fix --all --recipe verified-private-types --dry-run", snippet[1], "### WARNING")
}

func mustJSON(text string) []byte {
	return []byte(`"` + strings.NewReplacer("\\", `\\`, "\"", `\"`, "\n", `\n`, "\t", `\t`).Replace(text) + `"`)
}

func TestTextWidthClippingAndWrapping(t *testing.T) {
	for text, cells := range map[string]int{"e\u0301\u200b": 1, "\u0301\u200d": 0, "x\ufe0f": 1, "⌚\ufe0e": 1,
		"©\ufe0f1\ufe0f\u20e3🇯🇵👨‍👩‍👧": 8, "表\U0001B001\U00020000": 6, "表👩🏽‍💻e\u0301": 5} {
		if got := cellWidth(text); got != cells {
			t.Errorf("cellWidth(%q)=%d", text, got)
		}
	}
	for _, item := range []struct{ got, want string }{
		{fit("e\u0301👩🏽‍💻表", 4), "e\u0301👩🏽‍💻…"}, {fit("x\ufe0f表", 3), "x\ufe0f表"}, {fit("foo👩🏽‍💻bar", 5), "foo…"},
		{fit("foo👩🏽‍💻bar", 6), "foo👩🏽‍💻…"}, {padRight("表表表", 4), "表… "}, {padRight("ab\u0301表", 3), "ab\u0301…"},
		{padRight("🇯🇵", 0), ""}, {fitTail("main.ts:42", 6), "…ts:42"}, {fitTail("ab👩🏽‍💻e\u0301", 4), "…👩🏽‍💻e\u0301"},
		{fitTail("表格", 2), "…"}, {fitTail("表格", 4), "表格"}, {fitTail("ab", 1), "…"}, {fitTail("ab", 0), ""},
	} {
		if item.got != item.want {
			t.Errorf("got %q, want %q", item.got, item.want)
		}
	}
	for _, item := range []struct {
		text  string
		width int
		want  []string
	}{
		{"表格👩🏽‍💻e\u0301", 3, []string{"表", "格", "👩🏽‍💻e\u0301"}}, {"ab \u0301cd", 3, []string{"ab \u0301", "cd"}},
		{"ab 👨‍👩‍👧x 表", 4, []string{"ab", "👨‍👩‍👧x", "表"}}, {"ab cd ef", 2, []string{"ab", "cd", "ef"}},
		{"表", 1, []string{"…"}}, {"", 4, []string{""}},
	} {
		if got := wrapLine(item.text, item.width, true); !slices.Equal(got, item.want) {
			t.Errorf("wrapLine(%q,%d)=%q", item.text, item.width, got)
		}
	}
	for _, text := range []string{"  one  two   three  ", "表 格 表 格", "abcdefghij"} {
		for width := 2; width < 9; width++ {
			lines := wrapLine(text, width, false)
			if strings.Join(lines, "") != text || slices.ContainsFunc(lines, func(line string) bool { return cellWidth(line) > width }) {
				t.Error(text, width, lines)
			}
		}
	}
}

func TestKeys(t *testing.T) {
	same := func(left, right action) bool {
		return left.kind == right.kind && left.delta == right.delta && left.text == right.text
	}
	for _, item := range []struct{ got, want action }{
		{navigationAction("", key{name: "home"}, 10), navigationAction("g", key{}, 10)},
		{navigationAction("", key{name: "end"}, 10), navigationAction("G", key{}, 10)},
		{navigationAction("", key{name: "tab", shift: true}, 10), action{kind: actionCycleMode, delta: -1}},
		{navigationAction("", key{name: "tab"}, 10), action{kind: actionCycleMode}},
		{navigationAction("", key{name: "u", ctrl: true}, 10), navigationAction("[", key{}, 10)},
		{searchAction("q", "", key{name: "u", ctrl: true}), action{kind: actionSetQuery}},
		{searchAction("q", "", key{name: "escape"}), action{kind: actionClearSearch}},
		{searchAction("خطأ\u3000src/index.ts  ", "", key{name: "w", ctrl: true}), query("خطأ\u3000")},
		{searchAction("file", " مرحبا 👩‍💻", key{}), query("file مرحبا 👩‍💻")},
		{searchAction("", "", key{name: "backspace"}), query("")},
	} {
		if !same(item.got, item.want) {
			t.Errorf("%+v, want %+v", item.got, item.want)
		}
	}
	for _, suffix := range []string{"x", "e\u0301", "👩‍💻", "🇪🇬", "مُ"} {
		if got := searchAction("file"+suffix, "", key{name: "backspace"}); got.text != "file" {
			t.Errorf("backspace over %q: %q", suffix, got.text)
		}
	}
	for _, text := range []string{"", "\x1b[A", "x\x1b[2J", "x\u009b1m", "x\n", "x\t", "\u2028", "\u202e"} {
		if got := searchAction("file", text, key{}); got.kind != actionNone {
			t.Errorf("accepted %q", text)
		}
	}
}

func TestInputDecoding(t *testing.T) {
	decoder := &keyDecoder{}
	names := []string{}
	emit := func(event keypress) { names = append(names, event.pressed.name) }
	// A key split over reads, then a lone Escape that only the timeout ends.
	decoder.feed([]byte("\x1b["), emit)
	decoder.feed([]byte("A\xe4\xb8"), emit)
	decoder.feed([]byte("\xad"), emit)
	if !decoder.feed([]byte("\x1b"), emit) {
		t.Error("no wait after Escape")
	}
	decoder.expire(emit)
	decoder.expire(emit)
	decoder.feed([]byte("\x03\x1b[Z\x1b[6~"), emit)
	if want := []string{"up", "", "escape", "c", "tab", "pagedown"}; !slices.Equal(names, want) {
		t.Errorf("%q", names)
	}
}
