package tui

// check-tui.ts: the browser's event loop. Every event runs on the loop's goroutine, one at a time.

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

const (
	firstFailureExitCode = 2
	interruptedExitCode  = 130
	terminatedExitCode   = 143
	// A fix scans the project before it writes, so a large one needs more than a moment.
	fixExitWait = 30 * time.Second
	// stopWait bounds the wait for a stopped child once the terminal is restored.
	stopWait = 15 * time.Second

	defaultColumns = 80
	defaultRows    = 24
)

// screen is the terminal the browser draws on.
type screen interface {
	// Write sends text. It returns false when the terminal has not taken it yet, and then calls drained once.
	Write(text string, drained func()) bool
	// Size is 0, 0 when the terminal does not say.
	Size() (columns, rows int)
	// Restore puts the terminal back as it was found. It is safe to call more than once.
	Restore()
}

// session is what the browser needs from the outside.
type session struct {
	screen screen
	// scan starts `loadwise check --json`.
	scan    func() Process
	fixer   Fixer
	notes   *noteLog
	open    func(path string, line, column *float64) bool
	copy    func(text string) bool
	after   func(wait time.Duration, run func()) (cancel func())
	project ProjectOptions
	cwd     string
	color   bool
	// windows stops a child at once, and wraps a line that fills the console's last cell.
	windows bool
}

type controller struct {
	session
	events chan func()
	done   chan struct{}

	state    *state
	snippets sourceSnippets

	rowsKey          string
	rowsFindings     **Finding
	rowsCount        int
	rowsExpanded     *groupSet
	rows             []row
	rowsForGroups    func(*groupSet) []row
	busy, stale      bool
	cleanedUp        bool
	applying         bool
	waitingForDrain  bool
	active, stopping Process
	leaveCode        *int
	cancelLeave      func()
	lastExitCode     int
	exitCode         int
	lastFrame        string
	lastCols         int
	lastRows         int
}

// parseScan is the report of a finished scan.
func parseScan(result Result, directory, cwd string) (*Report, error) {
	report, err := ParseReport(result.Stdout, directory, cwd)
	if err != nil {
		return nil, err
	}
	showTogether(report, result.Together)
	if result.Code >= firstFailureExitCode {
		// Keep an explicit checker failure first, but don't let an inapplicable checker hide a failed scan.
		if len(report.Coverage) == 0 || strings.Contains(report.Coverage[0], " not-applicable") {
			message := "Scan incomplete (exit " + strconv.Itoa(result.Code) + ")"
			report.Coverage = append([]string{message}, report.Coverage...)
		}
	}
	return report, nil
}

func (c *controller) projectName() string {
	paths := nodePath()
	if name := paths.Basename(paths.Resolve(c.cwd, c.project.Directory)); name != "" {
		return name
	}
	return c.project.Directory
}

func newController(options session, report *Report, scanCode int) *controller {
	c := &controller{session: options, events: make(chan func(), 64), done: make(chan struct{}),
		lastExitCode: scanCode, stale: scanCode >= firstFailureExitCode}
	c.state = newState(c.projectName(), report, "")
	// Open just the first group's preview without re-sorting the report for each simulated key.
	if rows := c.getRows(); len(rows) > 0 && rows[0].group != nil {
		c.state.expandedGroups = newGroups(rows[0].group.key)
		c.state.cursor, c.state.detailOpen = 1, true
	}
	return c
}

// post runs event on the loop; it is dropped once the browser is gone.
func (c *controller) post(event func()) {
	select {
	case c.events <- event:
	case <-c.done:
	}
}

// run draws the first frame, handles events until the user leaves and returns the exit code.
func (c *controller) run() int {
	defer c.cleanup()
	c.render()
	for !c.cleanedUp {
		(<-c.events)()
	}
	close(c.done)
	c.awaitStopped()
	return c.exitCode
}

// awaitStopped waits for what was stopped. A write that has begun is finished, so that no file is left half written.
// A fix run that has not come that far will not write any more.
func (c *controller) awaitStopped() {
	if c.stopping == nil {
		return
	}
	limit := time.After(stopWait)
	if run, inProcess := c.stopping.(*runProcess); inProcess {
		if !run.isWriting() {
			return
		}
		limit = nil
	}
	ended := make(chan struct{})
	go func() { c.stopping.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-limit:
	}
}

func (c *controller) getRows() []row {
	return c.rowsFor(c.state)
}

// Selection restoration and rendering share the same prepared rows, even during a view switch.
func (c *controller) rowsFor(s *state) []row {
	key := s.mode + "\x00" + s.sevFilter + "\x00" + s.checkerFilter + "\x00" + strconv.FormatBool(s.fixableOnly) +
		"\x00" + s.query
	var first **Finding
	if len(s.findings) > 0 {
		first = &s.findings[0]
	}
	if c.rowsForGroups == nil || c.rowsKey != key || c.rowsFindings != first || c.rowsCount != len(s.findings) {
		c.rowsKey, c.rowsFindings, c.rowsCount = key, first, len(s.findings)
		c.rowsForGroups = prepareRows(s)
		c.rowsExpanded = nil
	}
	if c.rowsExpanded != s.expandedGroups {
		c.rowsExpanded = s.expandedGroups
		c.rows = c.rowsForGroups(c.rowsExpanded)
	}
	return c.rows
}

func (c *controller) size() (int, int) {
	columns, rows := c.screen.Size()
	if columns <= 0 {
		columns = defaultColumns
	}
	if rows <= 0 {
		rows = defaultRows
	}
	return columns, rows
}

func (c *controller) resized() {
	if columns, rows := c.size(); columns != c.lastCols || rows != c.lastRows {
		c.render()
	}
}

func (c *controller) drained() {
	c.waitingForDrain = false
	c.render()
}

func (c *controller) render() {
	if c.cleanedUp {
		return
	}
	columns, rows := c.size()
	if c.state.confirmUnsafeID != "" && !canRenderFrame(columns, rows) {
		c.apply(action{kind: actionClearConfirm})
	}
	if c.waitingForDrain {
		return
	}
	c.lastCols, c.lastRows = columns, rows
	// Windows consoles may wrap the last cell before the trailing clear-to-end sequence.
	frameColumns := columns
	if c.windows && canRenderFrame(columns-1, rows) {
		frameColumns--
	}
	frame := renderFrame(c.state, c.getRows(),
		frameOptions{cols: frameColumns, rows: rows, color: c.color, snippet: c.snippets.get})
	if frame == c.lastFrame {
		return
	}
	c.lastFrame = frame
	if !c.screen.Write(frame, func() { c.post(c.drained) }) {
		c.waitingForDrain = true
	}
}

func (c *controller) paneHeights(rows []row) (listHeight, detailHeight int) {
	detail := !c.state.helpOpen && c.state.detailOpen && findingAt(rows, c.state.cursor) != nil
	_, height := c.size()
	return layoutHeights(height, detail)
}

func (c *controller) apply(act action) {
	rows := c.getRows()
	listHeight, _ := c.paneHeights(rows)
	c.state = applyAction(c.state, act, listHeight, c.rowsFor)
}

func (c *controller) setStatus(message string) {
	c.apply(action{kind: actionSetStatus, text: message})
	c.render()
}

func (c *controller) stopActive() {
	if c.active == nil {
		return
	}
	c.active.Stop()
	c.stopping, c.active = c.active, nil
}

func (c *controller) cleanup() {
	if c.cleanedUp {
		return
	}
	c.cleanedUp = true
	c.stopActive()
	c.screen.Restore()
}

func (c *controller) leave(code int) {
	if c.cancelLeave != nil {
		c.cancelLeave()
	}
	if !c.cleanedUp {
		c.exitCode = code
	}
	c.cleanup()
}

func (c *controller) finish(code int) {
	// Windows stops a child at once, which would leave a started fix with only some of its files written.
	if !c.windows || !c.applying || c.leaveCode != nil || c.cleanedUp {
		c.leave(code)
		return
	}
	c.leaveCode = &code
	c.cancelLeave = c.after(fixExitWait, func() { c.post(func() { c.leave(code) }) })
	c.setStatus("Finishing the current fix. Press Ctrl+C again to stop it now.")
}

func (c *controller) disconnected() {
	// A closed terminal reports both an end and a close; the second must not cut the wait short.
	if c.leaveCode != nil {
		return
	}
	if c.busy {
		c.finish(interruptedExitCode)
		return
	}
	c.finish(c.lastExitCode)
}

// start tracks a child and posts then with its result.
func (c *controller) start(child Process, then func(Result)) {
	c.active = child
	go func() {
		result := child.Wait()
		c.post(func() {
			if c.active == child {
				c.active = nil
			}
			if !c.cleanedUp {
				then(result)
			}
		})
	}()
}

func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(jskit.Trim(text), "\n")
	return strings.TrimSuffix(line, "\r")
}

type fixRun struct {
	targets  []*Finding
	batches  []fixBatch
	bulk     bool
	safeOnly bool
	applied  int
	failure  string
}

func (c *controller) runFixes(targets []*Finding, bulk bool) {
	if len(targets) == 0 {
		c.setStatus("No safe fixes in current view (unsafe fixes require individual f + y).")
		return
	}
	c.busy, c.applying = true, true
	run := &fixRun{targets: targets, batches: fixBatches(targets), bulk: bulk, safeOnly: true}
	for _, target := range targets {
		run.safeOnly = run.safeOnly && target.FixSafety == safetySafe
	}
	c.nextBatch(run)
}

func (c *controller) nextBatch(run *fixRun) {
	if len(run.batches) == 0 {
		c.reportFixes(run)
		c.applying, c.busy = false, false
		return
	}
	batch := run.batches[0]
	run.batches = run.batches[1:]
	label := "fix #" + batch.ids[0]
	if run.bulk {
		label = strconv.Itoa(len(batch.ids)) + " safe " + batch.checker + " fix" + plural(len(batch.ids), "", "es")
	}
	c.setStatus("Applying " + label + "...")
	previews := map[string]together{}
	for _, target := range run.targets {
		if target.together != nil && target.CheckerShort == batch.checker && slices.Contains(batch.ids, target.ID) {
			previews[target.ID] = *target.together
		}
	}
	child := c.fixer.Start(FixRequest{Checker: batch.checker, IDs: batch.ids, SafeOnly: run.safeOnly, Together: previews,
		Findings: approved(run.targets, batch)})
	c.start(child, func(result Result) {
		if c.leaveCode != nil {
			c.leave(*c.leaveCode)
			return
		}
		fixed, reason := readFixResult(result.Stdout, batch.ids)
		if len(fixed) > 0 {
			c.apply(action{kind: actionMarkFixed, ids: fixed, text: batch.checker})
			c.snippets.clear()
			run.applied += len(fixed)
		}
		if len(fixed) < len(batch.ids) && run.failure == "" {
			for _, candidate := range []string{reason, firstLine(result.Stderr), "no applied fix reported"} {
				if candidate != "" {
					run.failure = candidate
					break
				}
			}
		}
		c.nextBatch(run)
	})
}

// noted puts the first new warning after a status.
func (c *controller) noted(status string) string {
	if note := c.notes.fresh(); note != "" {
		return status + " " + note
	}
	return status
}

func (c *controller) reportFixes(run *fixRun) {
	if !run.bulk {
		id := run.targets[0].ID
		if run.applied > 0 {
			c.setStatus(c.noted("Fixed #" + id + "."))
		} else {
			c.setStatus(c.noted("Fix #" + id + " failed: " + run.failure))
		}
		return
	}
	message := "Applied " + strconv.Itoa(run.applied) + " safe fix" + plural(run.applied, "", "es")
	if failed := len(run.targets) - run.applied; failed != 0 {
		message += " (" + strconv.Itoa(failed) + " failed): " + run.failure
	}
	c.setStatus(c.noted(message + "."))
}

func (c *controller) rescan() {
	selection, selected := rowAt(c.getRows(), c.state.cursor)
	previous := c.state
	c.busy = true
	c.setStatus("Rescanning...")
	c.start(c.scan(), func(result Result) {
		defer func() {
			c.busy = false
			c.render()
		}()
		c.lastExitCode = result.Code
		report, err := parseScan(result, c.project.Directory, c.cwd)
		if err != nil {
			c.lastExitCode, c.stale = firstFailureExitCode, true
			detail := firstLine(result.Stderr)
			if detail == "" {
				detail = "invalid scan report"
			}
			c.apply(action{kind: actionSetStatus, text: "Rescan failed: " + detail + ". Showing previous scan."})
			const warning = "Rescan failed. Showing previous scan."
			if !slices.Contains(c.state.coverage, warning) {
				c.state.coverage = append([]string{warning}, c.state.coverage...)
			}
			return
		}
		c.replaceReport(report, result.Code, previous, selection, selected)
	})
}

func (c *controller) replaceReport(report *Report, code int, previous *state, selection row, selected bool) {
	c.snippets.clear()
	c.stale = code >= firstFailureExitCode
	message := "Rescan complete."
	if c.stale {
		message = "Rescan incomplete."
	}
	old := c.state
	next := newState(c.projectName(), report, message)
	next.mode, next.sevFilter, next.checkerFilter = old.mode, old.sevFilter, old.checkerFilter
	next.fixableOnly, next.query, next.expandedGroups = old.fixableOnly, old.query, old.expandedGroups
	c.state = next
	rows := c.getRows()
	index := -1
	for position, at := range rows {
		var same bool
		switch {
		case !selected:
		case selection.group != nil:
			same = at.group != nil && at.group.key == selection.group.key
		case at.finding != nil && selection.finding.ID != "":
			same = at.finding.ID == selection.finding.ID && at.finding.CheckerShort == selection.finding.CheckerShort
		}
		if same {
			index = position
			break
		}
	}
	if index >= 0 {
		next.cursor, next.scrollTop, next.detailOpen = index, previous.scrollTop, previous.detailOpen
	} else if len(rows) > 0 {
		next.cursor = min(previous.cursor, len(rows)-1)
	}
}

func (c *controller) copyFinding(finding *Finding) {
	if finding == nil {
		c.setStatus("Select a finding to copy.")
		return
	}
	before := c.state
	text := formatFindingForClipboard(finding, c.snippets.get(finding))
	go func() {
		ok := c.copy(text)
		c.post(func() {
			if c.cleanedUp || before != c.state {
				return
			}
			label := finding.RuleID
			if finding.ID != "" {
				label = "#" + finding.ID
			}
			if ok {
				c.setStatus("✓ Copied " + label + " to clipboard.")
			} else {
				c.setStatus("Could not copy to clipboard.")
			}
		})
	}()
}

func (c *controller) openFinding(finding *Finding) {
	if finding == nil || finding.AbsPath == "" {
		c.setStatus("Select a finding with a file path to open.")
		return
	}
	if !exists(finding.AbsPath) {
		c.setStatus("File not found: " + finding.AbsPath)
		return
	}
	before := c.state
	go func() {
		opened := c.open(finding.AbsPath, finding.Line, finding.Column)
		c.post(func() {
			if c.cleanedUp || before != c.state {
				return
			}
			if opened {
				c.setStatus("Opened " + finding.Location + " in editor.")
			} else {
				c.setStatus("Could not open " + finding.Location + " in editor.")
			}
		})
	}()
}

func (c *controller) fixFinding(finding *Finding) {
	switch {
	case finding == nil || !finding.Fixable || finding.Fixed:
		c.setStatus("Select a fixable finding to apply a fix.")
	case finding.FixSafety == safetyUnsafe:
		c.apply(action{kind: actionRequestUnsafeConfirm, text: finding.ID})
		c.render()
	default:
		c.runFixes([]*Finding{finding}, false)
	}
}

func (c *controller) confirmFix(text string) {
	finding := findingAt(c.getRows(), c.state.cursor)
	if (text == "y" || text == "Y") && finding != nil && finding.ID == c.state.confirmUnsafeID {
		confirmed := *c.state
		confirmed.confirmUnsafeID = ""
		c.state = &confirmed
		c.runFixes([]*Finding{finding}, false)
		return
	}
	c.apply(action{kind: actionClearConfirm})
	c.render()
}

func (c *controller) escapeKey() {
	_, detailHeight := c.paneHeights(c.getRows())
	switch {
	case c.state.helpOpen:
		c.apply(action{kind: actionToggleHelp})
	case detailHeight > 0:
		closed := *c.state
		closed.detailOpen = false
		c.state = &closed
	case c.state.query != "":
		c.apply(action{kind: actionClearSearch})
	default:
		c.finish(c.lastExitCode)
		return
	}
	c.render()
}

// scrollHelp is the keys that move the help; every other key waits until it is closed.
func (c *controller) scrollHelp(act action, pressed key) {
	switch {
	case act.kind == actionMove:
		c.state.helpOffset = max(0, c.state.helpOffset+act.delta)
	case act.kind == actionTop || pressed.name == "home":
		c.state.helpOffset = 0
	case act.kind == actionBottom || pressed.name == "end":
		c.state.helpOffset = lastRow
	default:
		return
	}
	c.render()
}

func (c *controller) command(text string, pressed key) {
	rows := c.getRows()
	listHeight, _ := c.paneHeights(rows)
	act := navigationAction(text, pressed, listHeight)
	if c.state.helpOpen && act.kind != actionToggleHelp {
		c.scrollHelp(act, pressed)
		return
	}
	fixRequested := text == "f" || text == "F"
	// Navigation can run ahead of a stalled screen. Don't act on an unseen selection.
	if c.waitingForDrain && (fixRequested || text == "o" || text == "y") {
		return
	}
	if fixRequested && c.stale {
		c.setStatus("Fixes paused. Press r to rescan successfully before applying fixes.")
		return
	}
	if act.kind != actionNone {
		c.state = applyAction(c.state, act, listHeight, c.rowsFor)
		c.render()
		return
	}
	at, _ := rowAt(rows, c.state.cursor)
	switch text {
	case "r":
		c.rescan()
	case "y":
		c.copyFinding(at.finding)
	case "o":
		c.openFinding(at.finding)
	case "f":
		c.fixFinding(at.finding)
	case "F":
		c.runFixes(bulkSafeTargets(c.state, at), true)
	}
}

func (c *controller) keypress(event keypress) {
	if c.cleanedUp {
		return
	}
	text, pressed := event.text, event.pressed
	if pressed.ctrl && pressed.name == "c" {
		c.finish(interruptedExitCode)
		return
	}
	if c.busy {
		return
	}
	if !canRenderFrame(c.size()) {
		if pressed.name == "q" {
			c.finish(c.lastExitCode)
		}
		return
	}
	switch {
	case c.state.confirmUnsafeID != "":
		if c.waitingForDrain {
			text = ""
		}
		c.confirmFix(text)
	case c.state.searchActive:
		if act := searchAction(c.state.query, text, pressed); act.kind != actionNone {
			c.apply(act)
			c.render()
		}
	case pressed.name == "q":
		c.finish(c.lastExitCode)
	case pressed.name == "escape":
		c.escapeKey()
	default:
		c.command(text, pressed)
	}
}
