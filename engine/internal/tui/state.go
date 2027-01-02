package tui

// state.ts. A state is a value: an action returns a new one and leaves the findings and groups of the old one alone.

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

const (
	modeRule = "rule"
	modeFile = "file"
	modeFlat = "flat"

	filterAll = "all"
)

var (
	modes      = []string{modeRule, modeFile, modeFlat}
	severities = []string{filterAll, levelError, levelWarning, levelNote}
)

type counts struct{ errors, warnings, notes, fixed, fixable, recipe int }

// groupSet is the Set of expanded groups. It is never changed once a state holds it, so its address says whether the
// rows built from it still stand.
type groupSet struct{ keys map[string]bool }

func newGroups(keys ...string) *groupSet {
	set := &groupSet{keys: map[string]bool{}}
	for _, key := range keys {
		set.keys[key] = true
	}
	return set
}

func (set *groupSet) has(key string) bool { return set.keys[key] }

func (set *groupSet) clone() *groupSet { return &groupSet{keys: maps.Clone(set.keys)} }

type state struct {
	projectName                    string
	findings                       []*Finding
	counts                         counts
	coverage                       []string
	ran, selected                  int
	mode, sevFilter, checkerFilter string
	fixableOnly                    bool
	query                          string
	searchActive                   bool
	expandedGroups                 *groupSet
	cursor, scrollTop              int
	detailOpen                     bool
	detailScroll                   int
	helpOpen                       bool
	helpOffset                     int
	confirmUnsafeID, statusMessage string
}

type groupRow struct {
	key, label, detail, level string
	count, fixableCount       int
	expanded                  bool
}

// row is a group header or a finding.
type row struct {
	group    *groupRow
	finding  *Finding
	indented bool
}

func rowAt(rows []row, index int) (row, bool) {
	if index < 0 || index >= len(rows) {
		return row{}, false
	}
	return rows[index], true
}

func findingAt(rows []row, index int) *Finding {
	at, _ := rowAt(rows, index)
	return at.finding
}

func computeCounts(findings []*Finding) counts {
	var total counts
	for _, finding := range findings {
		switch {
		case finding.Fixed:
			total.fixed++
		case finding.Fixable:
			total.fixable++
		case finding.Recipe != "":
			total.recipe++
		}
		switch finding.Level {
		case levelError:
			total.errors++
		case levelWarning:
			total.warnings++
		default:
			total.notes++
		}
	}
	return total
}

func newState(projectName string, report *Report, statusMessage string) *state {
	return &state{
		projectName: projectName, findings: report.Findings, counts: computeCounts(report.Findings),
		coverage: report.Coverage, ran: report.Ran, selected: report.Selected,
		mode: modeRule, sevFilter: filterAll, checkerFilter: filterAll,
		expandedGroups: newGroups(), statusMessage: statusMessage,
	}
}

func (s *state) matcher() func(*Finding) bool {
	needle := jskit.ToLowerCase(jskit.Trim(s.query))
	if needle == "" && !s.fixableOnly && s.sevFilter == filterAll && s.checkerFilter == filterAll {
		return nil
	}
	pathNeedle := filepath.ToSlash(needle)
	hasSeparator := strings.Contains(pathNeedle, "/")
	severity, checkerFilter, fixableOnly := s.sevFilter, s.checkerFilter, s.fixableOnly
	return func(finding *Finding) bool {
		if severity != filterAll && finding.Level != severity {
			return false
		}
		if checkerFilter != filterAll && finding.Pillar != checkerFilter {
			return false
		}
		if fixableOnly && (!finding.Fixable || finding.Fixed) {
			return false
		}
		if needle == "" || strings.Contains(finding.haystack, needle) {
			return true
		}
		if !hasSeparator {
			return false
		}
		if strings.EqualFold(needle, finding.Pillar+"/"+finding.RuleID) {
			return true
		}
		// Bulk fixes share this filter. Backslashes are literal filename characters on POSIX.
		location := filepath.ToSlash(finding.Location)
		if location == finding.Location && pathNeedle == needle {
			return false
		}
		return strings.Contains(jskit.ToLowerCase(location), pathNeedle)
	}
}

func filterFindings(s *state) []*Finding {
	matches := s.matcher()
	if matches == nil {
		return s.findings
	}
	kept := []*Finding{}
	for _, finding := range s.findings {
		if matches(finding) {
			kept = append(kept, finding)
		}
	}
	return kept
}

func findingGroupKey(mode string, finding *Finding) string {
	if mode == modeRule {
		return "rule:" + finding.Pillar + "/" + finding.RuleID
	}
	return "file:" + finding.File
}

func collapseBreaks(text string) string {
	if !strings.ContainsAny(text, "\r\n") {
		return text
	}
	var out strings.Builder
	gap := false
	for index := 0; index < len(text); index++ {
		if text[index] == '\r' || text[index] == '\n' {
			if !gap {
				out.WriteByte(' ')
			}
			gap = true
			continue
		}
		out.WriteByte(text[index])
		gap = false
	}
	return out.String()
}

func newGroupRow(s *state, key string, finding *Finding) *groupRow {
	group := &groupRow{key: key, level: finding.Level, expanded: s.expandedGroups.has(key)}
	if s.mode == modeRule {
		group.label = finding.Pillar + "/" + finding.RuleID
		group.detail = collapseBreaks(finding.Message)
	} else if group.label = finding.File; group.label == "" {
		group.label = "Project"
	}
	return group
}

type findingGroup struct {
	row   *groupRow
	items []*Finding
}

// prepareRows filters and orders the groups once; folding them changes only the visible rows.
func prepareRows(s *state) func(*groupSet) []row {
	matches := s.matcher()
	if s.mode == modeFlat {
		rows := []row{}
		for _, finding := range s.findings {
			if matches == nil || matches(finding) {
				rows = append(rows, row{finding: finding})
			}
		}
		return func(*groupSet) []row { return rows }
	}
	byKey := map[string]*findingGroup{}
	groups := []*findingGroup{}
	for _, finding := range s.findings {
		if matches != nil && !matches(finding) {
			continue
		}
		key := findingGroupKey(s.mode, finding)
		group := byKey[key]
		if group == nil {
			group = &findingGroup{row: newGroupRow(s, key, finding)}
			byKey[key] = group
			groups = append(groups, group)
		}
		if severityRank(finding.Level) < severityRank(group.row.level) {
			group.row.level = finding.Level
		}
		group.row.count++
		if finding.Fixable && !finding.Fixed {
			group.row.fixableCount++
		}
		group.items = append(group.items, finding)
	}
	slices.SortStableFunc(groups, func(left, right *findingGroup) int {
		if order := severityRank(left.row.level) - severityRank(right.row.level); order != 0 {
			return order
		}
		if order := right.row.count - left.row.count; order != 0 {
			return order
		}
		return compareStrings(left.row.label, right.row.label)
	})
	return func(expanded *groupSet) []row {
		rows := []row{}
		for _, group := range groups {
			open := expanded.has(group.row.key)
			header := group.row
			if open != header.expanded {
				copied := *header
				copied.expanded = open
				header = &copied
			}
			rows = append(rows, row{group: header})
			if !open {
				continue
			}
			for _, finding := range group.items {
				rows = append(rows, row{finding: finding, indented: true})
			}
		}
		return rows
	}
}

func buildVisibleRows(s *state) []row { return prepareRows(s)(s.expandedGroups) }

func clampCursor(s *state, rowCount, listHeight int) {
	s.cursor = max(0, min(s.cursor, max(0, rowCount-1)))
	visible := max(1, listHeight)
	s.scrollTop = min(s.scrollTop, s.cursor)
	if s.cursor >= s.scrollTop+visible {
		s.scrollTop = s.cursor - visible + 1
	}
	s.scrollTop = max(0, min(s.scrollTop, max(0, rowCount-visible)))
}

type actionType int

const (
	actionNone actionType = iota
	actionMove
	actionTop
	actionBottom
	actionToggle
	actionCycleMode
	actionSetMode
	actionResetFilters
	actionCycleSeverity
	actionCycleChecker
	actionToggleFixable
	actionExpandAll
	actionCollapseAll
	actionToggleAllGroups
	actionCollapseOrParent
	actionExpandOrDetail
	actionJumpFinding
	actionScrollDetail
	actionStartSearch
	actionSetQuery
	actionEndSearch
	actionClearSearch
	actionToggleHelp
	actionMarkFixed
	actionSetStatus
	actionRequestUnsafeConfirm
	actionClearConfirm
)

// action is TuiAction. delta is also the direction of cycleMode; text is a mode, query, status or finding id.
type action struct {
	kind  actionType
	delta int
	text  string
	ids   map[string]bool
}

func resetCursor(next *state) { next.cursor, next.scrollTop, next.detailScroll = 0, 0, 0 }

func restoreSelection(next *state, selected row, listHeight int, remaining []row) {
	index := slices.IndexFunc(remaining, func(candidate row) bool {
		if candidate.group != nil {
			return selected.group != nil && candidate.group.key == selected.group.key
		}
		return candidate.finding == selected.finding
	})
	if index >= 0 {
		next.cursor = index
	} else {
		next.detailScroll = 0
	}
	clampCursor(next, len(remaining), listHeight)
}

// markFixed marks the findings of one checker; action.text is its short name.
func markFixed(s *state, act action, listHeight int, rowsFor func(*state) []row) *state {
	copied := *s
	next := &copied
	next.confirmUnsafeID = ""
	if len(act.ids) == 0 {
		return next
	}
	changed := false
	for index, finding := range s.findings {
		if finding.Fixed || finding.CheckerShort != act.text || !act.ids[finding.ID] {
			continue
		}
		if !changed {
			next.findings = slices.Clone(s.findings)
			changed = true
		}
		fixed := *finding
		fixed.Fixed = true
		next.findings[index] = &fixed
		next.counts.fixed++
		if finding.Fixable {
			next.counts.fixable--
		} else if finding.Recipe != "" {
			next.counts.recipe--
		}
	}
	if next.fixableOnly && changed {
		selected, _ := rowAt(rowsFor(s), s.cursor)
		restoreSelection(next, selected, listHeight, rowsFor(next))
	}
	return next
}

func updateSearch(next *state, act action) bool {
	if act.kind == actionStartSearch || act.kind == actionEndSearch {
		next.searchActive = act.kind == actionStartSearch
		next.helpOpen = false
		next.statusMessage = ""
		return true
	}
	if act.kind != actionSetQuery && act.kind != actionClearSearch {
		return false
	}
	query := ""
	if act.kind == actionSetQuery {
		query = act.text
	} else {
		next.searchActive = false
	}
	if jskit.ToLowerCase(jskit.Trim(next.query)) != jskit.ToLowerCase(jskit.Trim(query)) {
		resetCursor(next)
	}
	next.query = query
	return true
}

// applyAction returns the state after act. Callers without a row cache can pass nil.
func applyAction(s *state, act action, listHeight int, rowsFor func(*state) []row) *state {
	if rowsFor == nil {
		rowsFor = buildVisibleRows
	}
	if act.kind == actionMarkFixed {
		return markFixed(s, act, listHeight, rowsFor)
	}
	copied := *s
	next := &copied
	switch act.kind {
	case actionClearConfirm:
		next.confirmUnsafeID, next.statusMessage = "", "Cancelled."
		return next
	case actionRequestUnsafeConfirm:
		next.confirmUnsafeID = act.text
		next.statusMessage = "Unsafe fix #" + act.text + " requires review — press y to apply, any other key to cancel."
		return next
	case actionSetStatus:
		next.statusMessage = act.text
		return next
	case actionScrollDetail:
		next.detailScroll = max(0, s.detailScroll+act.delta)
		return next
	case actionToggleHelp:
		next.helpOpen = !s.helpOpen
		next.helpOffset = 0
		return next
	}
	if updateSearch(next, act) || act.kind == actionSetMode && act.text == s.mode {
		return next
	}
	if changeFilters(next, act) {
		resetCursor(next)
		if next.mode == s.mode {
			return next
		}
		selected, _ := rowAt(rowsFor(s), s.cursor)
		if selected.finding == nil {
			return next
		}
		if next.mode != modeFlat {
			next.expandedGroups = next.expandedGroups.clone()
			next.expandedGroups.keys[findingGroupKey(next.mode, selected.finding)] = true
		}
		restoreSelection(next, selected, listHeight, rowsFor(next))
		return next
	}
	return navigate(next, act, rowsFor(s), listHeight)
}

func cycle(values []string, current string, step int) string {
	return values[(slices.Index(values, current)+step+len(values))%len(values)]
}

func changeFilters(next *state, act action) bool {
	switch act.kind {
	case actionCycleMode:
		step := act.delta
		if step == 0 {
			step = 1
		}
		next.mode, next.detailOpen = cycle(modes, next.mode, step), false
	case actionSetMode:
		next.mode, next.detailOpen = act.text, false
	case actionResetFilters:
		next.sevFilter, next.checkerFilter, next.fixableOnly = filterAll, filterAll, false
		next.query, next.searchActive, next.statusMessage = "", false, "Filters reset."
	case actionCycleSeverity:
		next.sevFilter = cycle(severities, next.sevFilter, 1)
	case actionCycleChecker:
		options := []string{filterAll}
		for _, finding := range next.findings {
			if !slices.Contains(options, finding.Pillar) {
				options = append(options, finding.Pillar)
			}
		}
		next.checkerFilter = options[(slices.Index(options, next.checkerFilter)+1)%len(options)]
	case actionToggleFixable:
		next.fixableOnly = !next.fixableOnly
	default:
		return false
	}
	return true
}

func parentIndex(rows []row, cursor int) int {
	for cursor > 0 && findingAt(rows, cursor) != nil {
		cursor--
	}
	return cursor
}

func changeAllGroups(next *state, act action, rows []row, listHeight int) *state {
	if next.mode == modeFlat || len(rows) == 0 {
		return next
	}
	expand := act.kind == actionExpandAll || act.kind == actionToggleAllGroups &&
		slices.ContainsFunc(rows, func(at row) bool { return at.group != nil && !at.group.expanded })
	expanded := next.expandedGroups.clone()
	groupIndex := parentIndex(rows, next.cursor)
	selected, _ := rowAt(rows, groupIndex)
	cursor := next.cursor
	nextGroupIndex := 0
	for _, at := range rows {
		group := at.group
		if group == nil {
			continue
		}
		if expand {
			expanded.keys[group.key] = true
		} else {
			delete(expanded.keys, group.key)
		}
		// Expanding earlier groups shifts the selection. Keep the same child, or its parent on collapse.
		if group == selected.group {
			next.cursor = nextGroupIndex
			if expand {
				next.cursor += cursor - groupIndex
			}
		}
		if expand {
			nextGroupIndex += group.count + 1
		} else {
			nextGroupIndex++
		}
	}
	next.expandedGroups = expanded
	if !expand {
		next.detailOpen = false
	}
	next.detailScroll = 0
	clampCursor(next, nextGroupIndex, listHeight)
	next.statusMessage = "Collapsed all groups."
	if expand {
		next.statusMessage = "Expanded all groups."
	}
	return next
}

func jumpFinding(next *state, rows []row, delta, listHeight int) *state {
	if len(rows) == 0 {
		return next
	}
	cursor := max(0, min(next.cursor, len(rows)-1))
	// A collapsed group stands in for its children. Moving forward from its header enters it.
	step := func(index int) int { return (index + delta + len(rows)) % len(rows) }
	index := step(cursor)
	if delta == 1 && rows[cursor].group != nil {
		index = cursor
	}
	candidate := rows[index]
	next.cursor = index
	if candidate.group != nil && candidate.group.expanded {
		next.cursor = step(index)
	}
	target := rows[next.cursor]
	rowCount := len(rows)
	if target.group != nil {
		next.expandedGroups = next.expandedGroups.clone()
		next.expandedGroups.keys[target.group.key] = true
		rowCount += target.group.count
		if delta == 1 {
			next.cursor++
		} else {
			next.cursor += target.group.count
		}
	}
	if next.cursor != cursor || target.group != nil {
		next.detailScroll = 0
	}
	clampCursor(next, rowCount, listHeight)
	return next
}

func activateRow(next *state, act action, rows []row, listHeight int) *state {
	current, ok := rowAt(rows, next.cursor)
	if !ok {
		return next
	}
	if group := current.group; group != nil {
		expand := act.kind == actionExpandOrDetail
		if act.kind == actionToggle {
			expand = !group.expanded
		}
		if expand == group.expanded {
			return next
		}
		expanded := next.expandedGroups.clone()
		rowCount := len(rows) - group.count
		if expand {
			expanded.keys[group.key] = true
			rowCount = len(rows) + group.count
		} else {
			delete(expanded.keys, group.key)
		}
		next.expandedGroups = expanded
		next.detailOpen, next.detailScroll = false, 0
		clampCursor(next, rowCount, listHeight)
		return next
	}
	switch act.kind {
	case actionCollapseOrParent:
		if current.indented {
			next.cursor = parentIndex(rows, next.cursor)
		}
		next.detailOpen, next.detailScroll = false, 0
		clampCursor(next, len(rows), listHeight)
	case actionExpandOrDetail:
		if !next.detailOpen {
			next.detailOpen, next.detailScroll = true, 0
		}
	case actionToggle:
		next.detailOpen = !next.detailOpen
		next.detailScroll = 0
	}
	return next
}

// lastRow is past any list, for a move to its end.
const lastRow = 1<<31 - 1

func navigate(next *state, act action, rows []row, listHeight int) *state {
	cursor := next.cursor
	switch act.kind {
	case actionExpandAll, actionCollapseAll, actionToggleAllGroups:
		return changeAllGroups(next, act, rows, listHeight)
	case actionTop:
		resetCursor(next)
		return next
	case actionBottom:
		next.cursor = len(rows) - 1
	case actionMove:
		next.cursor = max(-lastRow, min(lastRow, next.cursor+act.delta))
	case actionJumpFinding:
		return jumpFinding(next, rows, act.delta, listHeight)
	case actionExpandOrDetail:
		at, _ := rowAt(rows, cursor)
		if at.group == nil || !at.group.expanded {
			return activateRow(next, act, rows, listHeight)
		}
		next.cursor++
	case actionToggle, actionCollapseOrParent:
		return activateRow(next, act, rows, listHeight)
	default:
		return next
	}
	clampCursor(next, len(rows), listHeight)
	if next.cursor != cursor {
		next.detailScroll = 0
	}
	return next
}

func formatFindingForClipboard(finding *Finding, snippet []string) string {
	heading := "### " + strings.Map(unicode.ToUpper, finding.Level) + " `" + finding.Pillar + "/" + finding.RuleID + "`"
	if finding.ID != "" {
		heading += " (#" + finding.ID + ")"
	}
	parts := []string{heading, "Location: `" + finding.Location + "`", "", finding.Message}
	if finding.FixDiff != "" {
		parts = append(parts, "", "```diff", finding.FixDiff, "```")
	} else if len(snippet) > 0 {
		parts = append(append(append(parts, "", "```"), snippet...), "```")
	}
	if finding.Recipe != "" {
		parts = append(parts, "", "Recipe: `"+recipePreview(finding.Recipe)+"`")
	}
	return strings.Join(parts, "\n")
}
