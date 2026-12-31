package text

import "strings"

// StylePatchLine is stylePatchLine of lib/shared/system/terminal-style.ts: it colors a line of a sanitized unified diff.
func StylePatchLine(line string, enabled bool) string {
	if !enabled {
		return line
	}
	color := ansiDim
	switch {
	case strings.HasPrefix(line, "--- "), strings.HasPrefix(line, "+++ "):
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
