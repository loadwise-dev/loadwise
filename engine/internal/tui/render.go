package tui

// render.ts: one full frame of the screen.

import (
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiRed     = "\x1b[38;5;203m"
	ansiGreen   = "\x1b[38;5;114m"
	ansiYellow  = "\x1b[38;5;221m"
	ansiCyan    = "\x1b[38;5;81m"
	ansiMuted   = "\x1b[38;5;245m"
	ansiWhite   = "\x1b[97m"
	bgHeader    = "\x1b[48;5;236m"
	bgSubbar    = "\x1b[48;5;234m"
	bgSelect    = "\x1b[48;5;238m"
	bgTabActive = "\x1b[48;5;31m\x1b[97m"
	bgDiffDel   = "\x1b[48;5;52m"
	bgDiffAdd   = "\x1b[48;5;22m"
	bgConfirm   = "\x1b[48;5;136m\x1b[30m"
	clearEOL    = "\x1b[K"
)

func severityColor(level string) string {
	switch level {
	case levelError:
		return ansiRed
	case levelWarning:
		return ansiYellow
	}
	return ansiCyan
}

func severityPill(level string, color bool) string {
	label := "NTE"
	switch level {
	case levelError:
		label = "ERR"
	case levelWarning:
		label = "WRN"
	}
	if !color {
		return label
	}
	return ansiBold + severityColor(level) + label + ansiReset
}

// round is Math.round of a number that is not negative.
func round(number float64) int { return int(math.Floor(number + 0.5)) }

func scrollbarChar(index, listHeight, totalRows, scrollTop int) string {
	if totalRows <= listHeight || listHeight <= 0 {
		return ""
	}
	thumbSize := max(1, round(float64(listHeight)/float64(totalRows)*float64(listHeight)))
	maxScroll := max(1, totalRows-listHeight)
	thumbStart := min(listHeight-thumbSize,
		round(float64(scrollTop)/float64(maxScroll)*float64(listHeight-thumbSize)))
	if index >= thumbStart && index < thumbStart+thumbSize {
		return "█"
	}
	return "│"
}

// formatLine prints styled when there is one, else plain fitted to cols.
func formatLine(plain string, cols int, styled string) string {
	if styled != "" {
		return styled + clearEOL
	}
	return fit(plain, cols) + clearEOL
}

// when is text when a style is wanted, "" otherwise.
func when(color bool, text string) string {
	if color {
		return text
	}
	return ""
}

// Header, status, footer, selection, separator, two detail headers and one line of detail.
const minDetailRows = 8

func layoutHeights(rows int, detailOpen bool) (listHeight, detailHeight int) {
	body := max(1, rows-3) // Header, status and footer.
	if !detailOpen || rows < minDetailRows {
		return body, 0
	}
	detailHeight = min(body-2, max(4, min(int(math.Floor(float64(body)*0.45)), 18)))
	return body - detailHeight - 1, detailHeight
}

type frameOptions struct {
	cols, rows int
	color      bool
	// snippet is the source around a finding, nil when there is none.
	snippet func(*Finding) []string
}

func detailHeader(finding *Finding, cols int, color bool) []string {
	id := ""
	if finding.ID != "" {
		id = " #" + finding.ID
	}
	header := sanitize(strings.ToUpper(finding.Level) + "  " + finding.Pillar + "/" + finding.RuleID + id + "  " +
		finding.Location)
	lines := []string{formatLine(header, cols,
		when(color, " "+ansiBold+severityColor(finding.Level)+fit(header, cols-1)+ansiReset))}
	switch {
	case finding.Fixed:
		lines = append(lines, formatLine(" ✓ FIXED", cols, when(color, " "+ansiGreen+ansiBold+"✓ FIXED"+ansiReset)))
	case finding.Fixable:
		tag := " Safe fix"
		if finding.FixSafety == safetyUnsafe {
			tag = " Unsafe fix · review before applying"
		}
		lines = append(lines, formatLine(tag, cols, when(color, ansiCyan+fit(tag, cols)+ansiReset)))
	case finding.Recipe != "":
		tag := " [Recipe: " + recipePreview(finding.Recipe) + "]"
		lines = append(lines, formatLine(tag, cols, when(color, ansiCyan+fit(tag, cols)+ansiReset)))
	default:
		tag := " Manual fix · no automatic fix"
		lines = append(lines, formatLine(tag, cols, when(color, ansiMuted+fit(tag, cols)+ansiReset)))
	}
	return lines
}

type detailLine struct {
	text, shade string
	highlight   bool
}

func codeLineStyle(text string, diff bool) detailLine {
	switch {
	case diff && strings.HasPrefix(text, "- "):
		return detailLine{shade: bgDiffDel + ansiRed, highlight: true}
	case diff && strings.HasPrefix(text, "+ "):
		return detailLine{shade: bgDiffAdd + ansiGreen, highlight: true}
	case !diff && strings.HasPrefix(text, "▶"):
		return detailLine{shade: bgSelect + ansiYellow, highlight: true}
	}
	return detailLine{shade: ansiMuted}
}

var lineBreak = jsre.MustCompile(`\r?\n`, "")

func expandTabs(text string) string { return strings.ReplaceAll(text, "\t", "  ") }

func detailBody(finding *Finding, cols int, snippet []string) []detailLine {
	body := []detailLine{}
	for _, message := range lineBreak.Split(finding.Message) {
		for _, text := range wrapLine(sanitize(expandTabs(message)), cols-1, true) {
			body = append(body, detailLine{text: text})
		}
	}
	diff := finding.FixDiff != ""
	code := snippet
	if diff {
		code = lineBreak.Split(finding.FixDiff)
	}
	if len(code) == 0 {
		return body
	}
	title := "Source context:"
	if diff {
		title = "Suggested fix:"
	}
	body = append(body, detailLine{text: title, shade: ansiBold + ansiWhite})
	for _, line := range code {
		safe := sanitize(expandTabs(line))
		style := codeLineStyle(safe, diff)
		// A change at the end of a long line still needs to be visible before applying a fix.
		for _, text := range wrapLine(safe, cols-1, false) {
			style.text = text
			body = append(body, style)
		}
	}
	return body
}

func renderDetailLine(line detailLine, cols int, color bool) string {
	text := " " + line.text
	if !color || line.shade == "" {
		return text + clearEOL
	}
	if line.highlight {
		text = padRight(text, cols)
	}
	return line.shade + text + ansiReset + clearEOL
}

func renderDetailLines(s *state, finding *Finding, height int, options frameOptions) []string {
	cols, color := options.cols, options.color
	header := detailHeader(finding, cols, color)
	var snippet []string
	if finding.FixDiff == "" && options.snippet != nil {
		snippet = options.snippet(finding)
	}
	body := detailBody(finding, cols, snippet)
	budget := max(1, height-len(header))
	maxScroll := max(0, len(body)-budget)
	scroll := min(max(0, s.detailScroll), maxScroll)
	s.detailScroll = scroll
	visible := body[min(scroll, len(body)):min(scroll+budget, len(body))]

	position := strconv.Itoa(scroll+1) + "-" + strconv.Itoa(scroll+len(visible)) + "/" + strconv.Itoa(len(body))
	hint := ""
	if maxScroll > 0 {
		hint = " (lines " + position + " · [/] scroll)"
	}
	heading := " Detail & Suggested Fix" + hint + " "
	if maxScroll > 0 && length(heading) > cols-4 {
		heading = " [/] " + position + " "
	}
	title := fit(heading, cols-4)
	fill := strings.Repeat("─", max(0, cols-length(title)-4))
	border := fit("╭─"+title+fill+"─╮", cols) + clearEOL
	if color {
		border = ansiMuted + "╭─" + ansiReset + ansiBold + ansiCyan + title + ansiReset + ansiMuted + fill + "─╮" +
			ansiReset + clearEOL
	}
	lines := append([]string{border}, header...)
	for _, line := range visible {
		lines = append(lines, renderDetailLine(line, cols, color))
	}
	for len(lines) < height+1 {
		lines = append(lines, clearEOL)
	}
	return lines[:height+1]
}

// length is a JavaScript string length.
func length(text string) int {
	units := 0
	for _, character := range text {
		units++
		if character > 0xFFFF {
			units++
		}
	}
	return units
}

var modeTitles = map[string]string{modeRule: "Rule", modeFile: "File", modeFlat: "Flat"}

func headerLine(s *state, cols int, color bool) string {
	total := s.counts
	tabs := make([]string, len(modes))
	for index, mode := range modes {
		tabs[index] = " " + modeTitles[mode] + " "
		if s.mode == mode {
			tabs[index] = "[" + modeTitles[mode] + "]"
		}
	}
	tabsPlain := strings.Join(tabs, " ")
	fixed := ""
	if total.fixed > 0 {
		fixed = "  ✓ " + strconv.Itoa(total.fixed) + " fixed"
	}
	errorCount, warningCount, noteCount := strconv.Itoa(total.errors), strconv.Itoa(total.warnings), strconv.Itoa(total.notes)
	name := sanitize(s.projectName)
	left := " ◆ LOADWISE " + name + "  ● " + errorCount + " err  ▲ " + warningCount + " warn  ◆ " + noteCount +
		" note" + fixed
	gap := cols - cellWidth(left) - len(tabsPlain)
	if gap < 1 {
		mode := " [" + s.mode + "] "
		brand := " "
		if cols >= 30 {
			brand = " LOADWISE "
		}
		compact := padRight(brand+errorCount+"E "+warningCount+"W "+noteCount+"N", cols-len(mode)) + mode
		if color {
			return bgHeader + ansiBold + compact + ansiReset + clearEOL
		}
		return compact + clearEOL
	}
	if !color {
		return left + spaces(gap) + tabsPlain + clearEOL
	}
	brand := bgHeader + ansiBold + ansiCyan + " ◆ LOADWISE " + ansiReset + bgHeader + ansiWhite + ansiBold + name +
		ansiReset + bgHeader + "  "
	after := ansiReset + bgHeader
	pills := ansiRed + "● " + errorCount + " err" + after + "  " + ansiYellow + "▲ " + warningCount + " warn" + after +
		"  " + ansiCyan + "◆ " + noteCount + " note" + after
	if total.fixed > 0 {
		pills += "  " + ansiGreen + "✓ " + strconv.Itoa(total.fixed) + " fixed" + after
	}
	for index, mode := range modes {
		label := " " + modeTitles[mode] + " "
		if s.mode == mode {
			tabs[index] = bgTabActive + ansiBold + label + after
		} else {
			tabs[index] = ansiMuted + label + after
		}
	}
	return brand + pills + spaces(gap) + strings.Join(tabs, " ") + ansiReset + clearEOL
}

func filterSummary(s *state) string {
	filters := []string{}
	if s.sevFilter != filterAll {
		filters = append(filters, "sev:"+s.sevFilter)
	}
	if s.checkerFilter != filterAll {
		filters = append(filters, "chk:"+s.checkerFilter)
	}
	if s.fixableOnly {
		filters = append(filters, "fixable")
	}
	if s.query != "" && s.statusMessage != "" {
		filters = append(filters, `"`+sanitize(s.query)+`"`)
	}
	if len(filters) == 0 {
		return ""
	}
	return "  [" + strings.Join(filters, " · ") + "]"
}

func statusLine(s *state, rows []row, cols int, color bool) string {
	position := " 0/0 "
	if len(rows) > 0 {
		position = " " + strconv.Itoa(s.cursor+1) + "/" + strconv.Itoa(len(rows)) + " "
	}
	position = fit(position, cols-1)
	chip := filterSummary(s)
	var left string
	shade := ansiMuted
	switch {
	case s.searchActive:
		left = " /" + fitTail(sanitize(s.query), max(1, cols-length(position)-3)) + "▌"
		shade = ansiCyan
	case s.statusMessage != "":
		left, shade = " "+sanitize(s.statusMessage)+chip, ansiWhite
	case s.query != "":
		left, shade = ` ⌕ "`+sanitize(s.query)+`"`+chip+"  (Esc clears)", ansiCyan
	case len(s.coverage) > 0:
		more := ""
		if len(s.coverage) > 1 {
			more = " (+" + strconv.Itoa(len(s.coverage)-1) + " more)"
		}
		left, shade = " Coverage: "+sanitize(s.coverage[0])+more+chip, ansiYellow
	case chip != "":
		left = " Active:" + chip + "  (" + strconv.Itoa(s.ran) + "/" + strconv.Itoa(s.selected) + " checkers)"
		shade = ansiCyan
	default:
		total := s.counts
		manual := max(0, len(s.findings)-total.fixed-total.fixable-total.recipe)
		parts := []string{strconv.Itoa(total.fixable) + " fixable"}
		if total.recipe > 0 {
			parts = append(parts, strconv.Itoa(total.recipe)+" recipe")
		}
		parts = append(parts, strconv.Itoa(manual)+" manual")
		left = " " + strconv.Itoa(s.ran) + "/" + strconv.Itoa(s.selected) + " checkers · " +
			strconv.Itoa(len(s.findings)) + " findings (" + strings.Join(parts, " · ") + ")"
	}
	fitted := padRight(left, max(1, cols-length(position)))
	if color {
		return bgSubbar + shade + fitted + ansiReset + bgSubbar + ansiMuted + position + ansiReset + clearEOL
	}
	return fitted + position + clearEOL
}

var helpLines = []string{
	"↑↓  j/k     Move selection",
	"←→          Parent or fold / expand or enter",
	"Enter Space Detail or group",
	"n/N         Next / previous finding",
	"Home End    First / last row (g/G)",
	"PgUp PgDn   Move one page",
	"a           Fold / expand all groups",
	"Tab ⇧Tab    Next / previous view",
	"1/2/3       Rule / file / flat",
	"/           Search file, rule, #id or message",
	"s/c/x       Severity / checker / fixable",
	"0           Reset all filters",
	"[/]         Scroll detail (Ctrl+U/D)",
	"f/F         Fix one / safe in group or view",
	"o/y         Open in editor / copy Markdown",
	"r           Rescan project",
	"? h         Toggle help · q quit · Ctrl+C abort",
}

func renderHelp(s *state, cols, height int, color bool) []string {
	lines := helpLines
	if cols < 48 {
		lines = nil
		for _, line := range helpLines {
			lines = append(lines, wrapLine(line, cols, true)...)
		}
	}
	offset := max(0, min(s.helpOffset, len(lines)-height))
	s.helpOffset = offset
	status := padRight(" Shortcuts "+strconv.Itoa(offset+1)+"–"+strconv.Itoa(min(offset+height, len(lines)))+"/"+
		strconv.Itoa(len(lines)), cols)
	if color {
		status = bgSubbar + ansiCyan + status + ansiReset
	}
	out := []string{status + clearEOL}
	for index := range height {
		line := ""
		if offset+index < len(lines) {
			line = lines[offset+index]
		}
		styled := ""
		if separator := strings.Index(line, "  "); color && separator > 0 {
			styled = ansiCyan + ansiBold + line[:separator] + ansiReset + line[separator:]
		}
		out = append(out, formatLine(line, cols, styled))
	}
	return out
}

func renderEmpty(s *state, cols, height int, color bool) []string {
	message, shade := "  ✓ Zero findings — project is clean!", ansiGreen
	switch {
	case len(s.findings) > 0:
		message, shade = "  No findings match the current filter.", ansiMuted
	case s.ran == 0 || len(s.coverage) > 0 || s.ran != s.selected:
		message, shade = "  No findings reported. Check coverage.", ansiYellow
	}
	out := []string{formatLine(message, cols, when(color, shade+ansiBold+fit(message, cols)+ansiReset))}
	for range height - 1 {
		out = append(out, clearEOL)
	}
	return out
}

func groupText(group *groupRow, marker string, style bool, cols int, fileView bool) (plain, styled string) {
	chevron := "▸"
	if group.expanded {
		chevron = "▾"
	}
	name := sanitize(group.label)
	fixTag := ""
	if group.fixableCount > 0 {
		fixTag = " [" + strconv.Itoa(group.fixableCount) + " fix]"
	}
	detail := ""
	if !group.expanded && group.detail != "" {
		detail = "  " + sanitize(group.detail)
	}
	prefix := marker + "  " + chevron + " "
	count := strconv.Itoa(group.count)
	budget := max(5, cols-cellWidth(prefix)-8-len(count)-length(fixTag))
	label := fit(name, budget)
	if fileView {
		label = fitTail(name, budget)
	}
	plain = prefix + severityPill(group.level, false) + "  " + label + " (" + count + ")" + fixTag + detail
	if !style {
		return plain, ""
	}
	if fixTag != "" {
		fixTag = ansiCyan + fixTag + ansiReset
	}
	styled = prefix + severityPill(group.level, true) + "  " + ansiBold + ansiWhite + label + ansiReset + " " +
		ansiMuted + "(" + count + ")" + ansiReset + fixTag + ansiDim + detail + ansiReset
	return plain, styled
}

func findingTag(finding *Finding) string {
	switch {
	case finding.Fixed:
		return " ✓ FIXED"
	case finding.Fixable && finding.FixSafety == safetyUnsafe:
		return " [fix*]"
	case finding.Fixable:
		return " [fix]"
	case finding.Recipe != "":
		return " [recipe]"
	}
	return ""
}

func rowText(at row, selected, color bool, cols int, fileView bool) (plain, styled string) {
	marker := " "
	if selected {
		marker = "▌"
	}
	style := color && !selected
	if at.group != nil {
		return groupText(at.group, marker, style, cols, fileView)
	}
	finding := at.finding
	prefix := marker + " "
	if at.indented {
		prefix = marker + "   "
	}
	fixTag := findingTag(finding)
	// Leave a cell for the trailing ellipsis so clipping never eats the line number.
	budget := max(6, cols-length(prefix)-6-length(fixTag))
	id := ""
	if selected && finding.ID != "" {
		id = " #" + sanitize(finding.ID)
	}
	rule := ""
	if !at.indented || fileView {
		rule = sanitize(finding.RuleID) + "  "
	}
	// In flat and file views the path alone cannot distinguish different findings at the same site.
	ruleSpace := min(max(0, budget-18), cellWidth(rule))
	idTag := ""
	if budget-ruleSpace >= 18+cellWidth(id) {
		idTag = id
	}
	location := fitTail(sanitize(finding.Location), budget-ruleSpace-cellWidth(idTag))
	message := sanitize(finding.Message)
	plain = prefix + severityPill(finding.Level, false) + "  " + location + idTag + fixTag + "  " + rule + message
	if !style {
		return plain, ""
	}
	shade := ansiCyan
	if finding.Fixed {
		shade = ansiGreen
	}
	if fixTag != "" {
		fixTag = shade + fixTag + ansiReset
	}
	styled = prefix + severityPill(finding.Level, true) + "  " + location + ansiMuted + idTag + ansiReset + fixTag +
		"  " + ansiMuted + rule + ansiReset + message
	return plain, styled
}

func renderList(s *state, rows []row, listHeight, cols int, color bool) []string {
	if len(rows) == 0 {
		return renderEmpty(s, cols, listHeight, color)
	}
	out := make([]string, 0, listHeight)
	contentCols := cols
	if len(rows) > listHeight {
		contentCols = cols - 1
	}
	for index := range listHeight {
		at, ok := rowAt(rows, s.scrollTop+index)
		bar := scrollbarChar(index, listHeight, len(rows), s.scrollTop)
		if bar != "" && color {
			bar = ansiMuted + bar + ansiReset
		}
		if !ok {
			out = append(out, spaces(contentCols)+bar+clearEOL)
			continue
		}
		selected := s.scrollTop+index == s.cursor
		plain, styled := rowText(at, selected, color, contentCols, s.mode == modeFile)
		switch {
		case selected && color:
			body := padRight(strings.TrimPrefix(plain, "▌"), contentCols-1)
			out = append(out, bgSelect+ansiCyan+ansiBold+"▌"+ansiReset+bgSelect+ansiWhite+body+ansiReset+bar+clearEOL)
		case styled != "":
			body := styled
			if width := cellWidth(plain); width <= contentCols {
				body += spaces(contentCols - width)
			} else {
				body = padRight(plain, contentCols)
			}
			out = append(out, body+bar+clearEOL)
		default:
			out = append(out, padRight(plain, contentCols)+bar+clearEOL)
		}
	}
	return out
}

func shortcutHints(s *state, at row, ok bool, rows int) []string {
	switch {
	case !ok && len(s.findings) > 0:
		return []string{"0 reset filters", "/ search"}
	case !ok:
		return []string{"r rescan"}
	case at.group != nil:
		first := "Enter expand"
		if at.group.expanded {
			first = "Enter fold"
		}
		return []string{first, "n next finding", "/ search", "Tab view"}
	}
	finding := at.finding
	var hints []string
	if rows >= minDetailRows {
		if s.detailOpen {
			hints = append(hints, "Esc back")
		} else {
			hints = append(hints, "Enter details")
		}
	}
	if finding.Fixable && !finding.Fixed {
		if finding.FixSafety == safetyUnsafe {
			hints = append(hints, "f review")
		} else {
			hints = append(hints, "f fix")
		}
	}
	if !s.detailOpen {
		return append(hints, "/ search", "Tab view")
	}
	if finding.AbsPath != "" {
		hints = append(hints, "o open")
	}
	return append(hints, "y copy")
}

func footerLine(s *state, at row, ok bool, options frameOptions) string {
	cols, color := options.cols, options.color
	if s.confirmUnsafeID != "" {
		explanation := " ⚠ Unsafe fix #" + sanitize(s.confirmUnsafeID) + " — press y to apply, any other key to cancel"
		if cellWidth(explanation) > cols {
			explanation = " y apply · Esc back"
		}
		confirm := padRight(explanation, cols)
		if color {
			return bgConfirm + ansiBold + confirm + ansiReset + clearEOL
		}
		return confirm + clearEOL
	}
	if s.helpOpen || s.searchActive {
		hint := "Enter keep Esc clear · Ctrl+W word · Ctrl+U clear"
		if s.helpOpen {
			hint = "↑↓ scroll · Esc back"
		}
		text := padRight(hint, cols)
		if color {
			return bgHeader + ansiCyan + text + ansiReset + clearEOL
		}
		return text + clearEOL
	}
	const gap = "   "
	hints := shortcutHints(s, at, ok, options.rows)
	always := []string{"? help", "q quit"}
	for len(hints) > 0 && length(strings.Join(append(append([]string{}, hints...), always...), gap))+1 > cols {
		hints = hints[:len(hints)-1]
	}
	visible := append(append([]string{}, hints...), always...)
	plain := " " + strings.Join(visible, gap)
	padding := spaces(cols - length(plain))
	if !color {
		return plain + padding + clearEOL
	}
	for index, hint := range visible {
		split := strings.IndexByte(hint, ' ')
		visible[index] = ansiCyan + ansiBold + hint[:split] + ansiReset + bgHeader + ansiMuted + hint[split:]
	}
	return bgHeader + " " + strings.Join(visible, gap) + padding + ansiReset + clearEOL
}

// synchronizedOutput uses DEC mode 2026, which prevents tearing on terminals that support it.
func synchronizedOutput(lines []string) string {
	return "\x1b[?2026h\x1b[H" + strings.Join(lines, "\n") + "\x1b[?2026l"
}

func canRenderFrame(cols, rows int) bool { return cols >= 20 && rows >= 4 }

// renderFrame also keeps the cursor and detail offset of s in step with the viewport the user actually sees.
func renderFrame(s *state, rows []row, options frameOptions) string {
	cols, color := options.cols, options.color
	if !canRenderFrame(cols, options.rows) {
		message := "Resize or q to quit"
		if s.confirmUnsafeID != "" {
			message = "Esc to cancel fix"
		}
		lines := []string{formatLine(message, cols, "")}
		for range max(0, options.rows-1) {
			lines = append(lines, clearEOL)
		}
		return synchronizedOutput(lines)
	}
	// A filter or a successful fix can remove the last selected finding.
	selected, ok := rowAt(rows, min(s.cursor, len(rows)-1))
	var detail *Finding
	if !s.helpOpen && s.detailOpen {
		detail = selected.finding
	}
	listHeight, detailHeight := layoutHeights(options.rows, detail != nil)
	clampCursor(s, len(rows), listHeight)
	out := []string{headerLine(s, cols, color)}
	if s.helpOpen {
		out = append(out, renderHelp(s, cols, listHeight, color)...)
	} else {
		out = append(out, statusLine(s, rows, cols, color))
		out = append(out, renderList(s, rows, listHeight, cols, color)...)
	}
	if detail != nil && detailHeight > 0 {
		out = append(out, renderDetailLines(s, detail, detailHeight, options)...)
	}
	out = append(out, footerLine(s, selected, ok, options))
	return synchronizedOutput(out)
}
