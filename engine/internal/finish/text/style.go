package text

import (
	"strings"
	"unicode/utf8"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	ansiReset      = "\x1b[0m"
	ansiBold       = "\x1b[1m"
	ansiDim        = "\x1b[2m"
	ansiRed        = "\x1b[31m"
	ansiGreen      = "\x1b[32m"
	ansiYellow     = "\x1b[33m"
	ansiCyan       = "\x1b[36m"
	ansiMagenta    = "\x1b[35m"
	ansiBoldRed    = "\x1b[1;31m"
	ansiBoldGreen  = "\x1b[1;32m"
	ansiBoldYellow = "\x1b[1;33m"
	ansiBoldCyan   = "\x1b[1;36m"
	ansiBoldWhite  = "\x1b[1;37m"
	ansiDimCyan    = "\x1b[2;36m"

	jsSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
)

var (
	styleSingleFindingRe = regexp.MustCompile(`^(` + jsNotSpace + jsDot + `*:\d+(?::\d+)?) (\[[^\]]+\]) (critical|high|medium|low)(?:: (` + jsDot + `*))?$`)
	styleGroupedHeaderRe = regexp.MustCompile(`^(\[[^\]]+\]) (critical|high|medium|low)(?: (\(\d+ findings\)))?(?:: (` + jsDot + `*))?$`)
	styleGroupedLocRe    = regexp.MustCompile(`^( {2})(` + jsNotSpace + jsDot + `*:\d+:\d+)( #[a-f0-9-]+)?$`)
	styleAddDiffRe       = regexp.MustCompile(`^` + jsSpace + `+\+ `)
	styleDelDiffRe       = regexp.MustCompile(`^` + jsSpace + `+- `)
	styleReviewCmdRe     = regexp.MustCompile(`^(` + jsSpace + `*)(After individual review:|Fix all:) (` + jsDot + `+)$`)
	styleLabelLineRe     = regexp.MustCompile(`^(` + jsSpace + `*)(Fix \([^)]+\):|Example \([^)]+\):|Hot path:|Note:|Impact:|Why:)(` + jsDot + `*)$`)
	styleCleanSummaryRe  = regexp.MustCompile(`^(?:[A-Za-z]+: )?\d+ (?:(?:source|graph) )?file(?:s|\(s\))?\b` + jsDot + `*\b0 finding(?:s|\(s\))`)
	styleFoundSummaryRe  = regexp.MustCompile(`^(?:[A-Za-z]+: )?\d+ (?:(?:source|graph) )?file(?:s|\(s\))?\b` + jsDot + `*\b[1-9]\d* finding(?:s|\(s\))?`)
)

// StyleSectionHeader is styleSectionHeader of lib/shared/system/terminal-style.ts:
// `== Title ==` in plain text, bold cyan rule when color is enabled.
func StyleSectionHeader(title string, enabled bool) string {
	if !enabled {
		return sectionHeader(title)
	}
	bar := strings.Repeat("━", max(4, 52-utf8.RuneCountInString(title)))
	return ansiBoldCyan + "━━ " + title + " " + ansiDimCyan + bar + ansiReset
}

func styleSeverity(severity string) string {
	switch severity {
	case "critical":
		return ansiBoldRed + "critical" + ansiReset
	case "high":
		return ansiRed + ansiBold + "high" + ansiReset
	case "medium":
		return ansiBoldYellow + "medium" + ansiReset
	default:
		return ansiDimCyan + severity + ansiReset
	}
}

func styleFindingHeader(line string) (string, bool) {
	if m := styleSingleFindingRe.FindStringSubmatchIndex(line); m != nil {
		loc := line[m[2]:m[3]]
		rule := line[m[4]:m[5]]
		severity := line[m[6]:m[7]]
		explanation := ""
		if m[8] != -1 {
			explanation = ansiDim + ":" + ansiReset + " " + line[m[8]:m[9]]
		}
		return ansiCyan + loc + ansiReset + " " + ansiBoldWhite + rule + ansiReset + " " + styleSeverity(severity) + explanation, true
	}
	if m := styleGroupedHeaderRe.FindStringSubmatchIndex(line); m != nil {
		rule := line[m[2]:m[3]]
		severity := line[m[4]:m[5]]
		total := ""
		if m[6] != -1 {
			total = " " + ansiDim + line[m[6]:m[7]] + ansiReset
		}
		explanation := ""
		if m[8] != -1 {
			explanation = ansiDim + ":" + ansiReset + " " + line[m[8]:m[9]]
		}
		return ansiBoldWhite + rule + ansiReset + " " + styleSeverity(severity) + total + explanation, true
	}
	return "", false
}

// StyleTerminalLine is styleTerminalLine of lib/shared/system/terminal-style.ts:
// applies TTY color to a single already-sanitized output line.
func StyleTerminalLine(line string, enabled bool) string {
	if !enabled || line == "" {
		return line
	}
	if header, ok := styleFindingHeader(line); ok {
		return header
	}
	if m := styleGroupedLocRe.FindStringSubmatchIndex(line); m != nil {
		indent := line[m[2]:m[3]]
		loc := line[m[4]:m[5]]
		id := ""
		if m[6] != -1 {
			id = line[m[6]:m[7]]
		}
		return indent + ansiCyan + loc + ansiReset + ansiMagenta + id + ansiReset
	}
	if styleAddDiffRe.MatchString(line) {
		return ansiGreen + line + ansiReset
	}
	if styleDelDiffRe.MatchString(line) {
		return ansiRed + line + ansiReset
	}
	if m := styleReviewCmdRe.FindStringSubmatch(line); m != nil {
		return m[1] + ansiDim + m[2] + ansiReset + " " + ansiBoldCyan + m[3] + ansiReset
	}
	if m := styleLabelLineRe.FindStringSubmatch(line); m != nil {
		return m[1] + ansiDimCyan + m[2] + ansiReset + m[3]
	}
	if styleCleanSummaryRe.MatchString(line) {
		return ansiBoldGreen + "✓ " + line + ansiReset
	}
	if styleFoundSummaryRe.MatchString(line) {
		return ansiBoldYellow + line + ansiReset
	}
	return line
}

// StyleTerminalText is styleTerminalText of lib/shared/system/terminal-style.ts:
// applies TTY color to a multi-line already-sanitized text block, preserving trailing newline.
func StyleTerminalText(text string, enabled bool) string {
	if !enabled || text == "" {
		return text
	}
	endsWithNewline := strings.HasSuffix(text, "\n")
	body := text
	if endsWithNewline {
		body = text[:len(text)-1]
	}
	lines := strings.Split(body, "\n")
	for index, line := range lines {
		lines[index] = StyleTerminalLine(line, true)
	}
	styled := strings.Join(lines, "\n")
	if endsWithNewline {
		return styled + "\n"
	}
	return styled
}
