// Port of lib/shared/system/terminal-style.ts.
package system

import (
	"os"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
)

// TTY-aware ANSI styling for Loadwise terminal output.
// Always runs AFTER `terminalSafe()` so untrusted source code cannot inject escape sequences.
// When stdout is not a TTY, NO_COLOR is set, or an AI agent session is active, output stays plain text.

const (
	ansiReset      = "\x1b[0m"
	ansiBold       = "\x1b[1m"
	ansiDim        = "\x1b[2m"
	ansiRed        = "\x1b[31m"
	ansiGreen      = "\x1b[32m"
	ansiCyan       = "\x1b[36m"
	ansiMagenta    = "\x1b[35m"
	ansiBoldRed    = "\x1b[1;31m"
	ansiBoldGreen  = "\x1b[1;32m"
	ansiBoldYellow = "\x1b[1;33m"
	ansiBoldCyan   = "\x1b[1;36m"
	ansiBoldWhite  = "\x1b[1;37m"
	ansiDimCyan    = "\x1b[2;36m"
)

// minimumRuleWidth and sectionRuleWidth are the 4 and 52 of StyleSectionHeader.
const (
	minimumRuleWidth = 4
	sectionRuleWidth = 52
)

var (
	singleFindingHeader  = jsre.MustCompile(`^(\S.*:\d+(?::\d+)?) (\[[^\]]+\]) (critical|high|medium|low)(?:: (.*))?$`, "")
	groupedFindingHeader = jsre.MustCompile(`^(\[[^\]]+\]) (critical|high|medium|low)(?: (\(\d+ findings\)))?(?:: (.*))?$`, "")
	groupedLocation      = jsre.MustCompile(`^( {2})(\S.*:\d+:\d+)( #[a-f0-9-]+)?$`, "")
	addedDiffLine        = jsre.MustCompile(`^\s+\+ `, "")
	removedDiffLine      = jsre.MustCompile(`^\s+- `, "")
	reviewCommand        = jsre.MustCompile(`^(\s*)(After individual review:|Fix all:) (.+)$`, "")
	labelLine            = jsre.MustCompile(`^(\s*)(Fix \([^)]+\):|Example \([^)]+\):|Hot path:|Note:|Impact:|Why:)(.*)$`, "")
	cleanSummaryLine     = jsre.MustCompile(`^(?:[A-Za-z]+: )?\d+ (?:(?:source|graph) )?file(?:s|\(s\))?\b.*\b0 finding(?:s|\(s\))`, "")
	findingSummaryLine   = jsre.MustCompile(`^(?:[A-Za-z]+: )?\d+ (?:(?:source|graph) )?file(?:s|\(s\))?\b.*\b[1-9]\d* finding(?:s|\(s\))?`, "")
)

// streamIsTTY is `process.stdout.isTTY`.
func streamIsTTY() bool {
	info, err := os.Stdout.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// isAgentSession is isAgentSession of lib/shared/agent/agent-session.ts, which stays in Node. The same environment
// markers, read from the process environment.
// TODO(F-scan-program): Node owns this answer; pass it in the scan request instead of re-reading the environment.
func isAgentSession() bool {
	if value, set := os.LookupEnv("LOADWISE_AGENT"); set {
		return value == "1"
	}
	agent := jskit.Trim(os.Getenv("AI_AGENT"))
	if agent != "" && !agentDisabled.Test(agent) {
		return true
	}
	if jskit.Trim(os.Getenv("CODEX_TOOL_CALL_ID")) != "" && jskit.Trim(os.Getenv("CODEX_THREAD_ID")) != "" {
		return true
	}
	for _, marker := range []string{
		"CLAUDE_CODE_CHILD_SESSION", "CLAUDECODE", "CURSOR_AGENT", "WINDSURF_AGENT", "CLINE_ACTIVE", "ROO_CODE", "AIDER",
		"GEMINI_CLI", "COPILOT_AGENT",
	} {
		if os.Getenv(marker) == "1" {
			return true
		}
	}
	return false
}

var agentDisabled = jsre.MustCompile(`^(?:0|false|no|off|none|disabled)$`, "i")

// supportsColor is true when interactive ANSI color should be emitted for stdout.
func supportsColor() bool {
	if value, set := os.LookupEnv("NO_COLOR"); set && value != "" {
		return false
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	if forced, set := os.LookupEnv("FORCE_COLOR"); set {
		return forced != "0" && jskit.ToLowerCase(forced) != "false"
	}
	if isAgentSession() {
		return false
	}
	return streamIsTTY()
}

// colorEnabled is the `enabled = supportsColor()` default parameter.
func colorEnabled(enabled []bool) bool {
	if len(enabled) > 0 {
		return enabled[0]
	}
	return supportsColor()
}

// StyleSectionHeader formats a checker section header (`== Performance ==` in plain text, bold cyan rule in TTY).
func StyleSectionHeader(title string, enabled ...bool) string {
	if !colorEnabled(enabled) {
		return "== " + title + " =="
	}
	bar := strings.Repeat("━", max(minimumRuleWidth, sectionRuleWidth-jskit.Length(title)))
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
	}
	return ansiDimCyan + severity + ansiReset
}

// styleFindingHeader returns ok false (`undefined`) for a line that is not a finding header.
func styleFindingHeader(line string) (string, bool) {
	// Single finding: `path:line:col [rule #id] severity: message`
	if single := singleFindingHeader.Exec(line); single != nil {
		location, _ := single.Group(1)
		ruleName, _ := single.Group(2)
		severity, _ := single.Group(3)
		message, hasMessage := single.Group(4)
		explanation := ""
		if hasMessage {
			explanation = ansiDim + ":" + ansiReset + " " + message
		}
		return ansiCyan + location + ansiReset + " " + ansiBoldWhite + ruleName + ansiReset + " " + styleSeverity(severity) + explanation, true
	}
	// Grouped finding header: `[rule] severity: message (N findings)`
	if grouped := groupedFindingHeader.Exec(line); grouped != nil {
		ruleName, _ := grouped.Group(1)
		severity, _ := grouped.Group(2)
		count, _ := grouped.Group(3)
		message, hasMessage := grouped.Group(4)
		explanation := ""
		if hasMessage {
			explanation = ansiDim + ":" + ansiReset + " " + message
		}
		total := ""
		if count != "" {
			total = " " + ansiDim + count + ansiReset
		}
		return ansiBoldWhite + ruleName + ansiReset + " " + styleSeverity(severity) + total + explanation, true
	}
	return "", false
}

// StyleTerminalLine applies TTY color to a single already-sanitized output line.
func StyleTerminalLine(line string, enabled ...bool) string {
	if !colorEnabled(enabled) || line == "" {
		return line
	}

	if header, ok := styleFindingHeader(line); ok {
		return header
	}

	// Grouped finding location line: `  path:line:col #id`
	if location := groupedLocation.Exec(line); location != nil {
		indent, _ := location.Group(1)
		position, _ := location.Group(2)
		id, _ := location.Group(3)
		return indent + ansiCyan + position + ansiReset + ansiMagenta + id + ansiReset
	}

	// Diff lines in Fix blocks
	if addedDiffLine.Test(line) {
		return ansiGreen + line + ansiReset
	}
	if removedDiffLine.Test(line) {
		return ansiRed + line + ansiReset
	}

	// Actionable fix commands
	if command := reviewCommand.Exec(line); command != nil {
		indent, _ := command.Group(1)
		prefix, _ := command.Group(2)
		text, _ := command.Group(3)
		return indent + ansiDim + prefix + ansiReset + " " + ansiBoldCyan + text + ansiReset
	}

	// Labels (`  Fix (...)`, `  Example (...)`, `  Hot path: ...`, `  Note: ...`)
	if label := labelLine.Exec(line); label != nil {
		indent, _ := label.Group(1)
		name, _ := label.Group(2)
		rest, _ := label.Group(3)
		return indent + ansiDimCyan + name + ansiReset + rest
	}

	// Checker summary lines
	if cleanSummaryLine.Test(line) {
		return ansiBoldGreen + "✓ " + line + ansiReset
	}
	if findingSummaryLine.Test(line) {
		return ansiBoldYellow + line + ansiReset
	}

	return line
}

// StylePatchLine colors a sanitized unified diff. Paths and source keep their markers in plain-text output.
func StylePatchLine(line string, enabled ...bool) string {
	if !colorEnabled(enabled) {
		return line
	}
	color := ansiDim
	switch {
	case strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ "):
		color = ansiBoldWhite
	case strings.HasPrefix(line, "@@ "):
		color = ansiCyan
	case strings.HasPrefix(line, "+"):
		color = ansiGreen
	case strings.HasPrefix(line, "-"):
		color = ansiRed
	}
	return color + line + ansiReset
}

// StyleTerminalText applies TTY color to a multi-line already-sanitized text block, preserving trailing newline.
func StyleTerminalText(text string, enabled ...bool) string {
	if !colorEnabled(enabled) || text == "" {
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
