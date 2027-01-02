// Workspace glob patterns. Kept in step with lib/shared/workspace-patterns.ts, which the Node API uses.
// Workspace globs declared by a manifest, a lerna.json or a pnpm-workspace.yaml, read without a YAML parser.
package sharedcore

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

var (
	yamlSpecialGlob    = jsre.MustCompile(`(?:^\?(?:[ \t]|$)|:(?:[ \t]|$))`, "")
	yamlBasePrefixed   = jsre.MustCompile(`^(?:0o[0-7]+|0x[0-9a-fA-F]+)$`, "")
	yamlScalarGlob     = jsre.MustCompile(`^(?:[!&*]|[-+]?(?:\.\d+|\d+(?:\.\d*)?)(?:e[-+]?\d+)?$|true$|false$|null$|~$)`, "i")
	flowSeparator      = jsre.MustCompile(`^(?:\s|#[^\r\n]*(?:\r?\n|$))*`, "")
	flowValue          = jsre.MustCompile(`^(?:"(?:[^"\\\r\n]|\\.)*"|'(?:[^'\r\n]|'')*'|((?:[^\s,[\]{}"'#]#*|[ \t])+))`, "")
	flowEnd            = jsre.MustCompile(`^\][ \t]*(?:#[^\r\n]*)?(?:\r?\n|$)`, "")
	pnpmFlowStart      = jsre.MustCompile(`^(?:packages|'packages'|"packages")[ \t]*:[ \t]*(?:(?:#[^\r\n]*)?\r?\n(?:[ \t]*(?:#[^\r\n]*)?\r?\n)*[ \t]+)?(?=\[)`, "m")
	blockItem          = jsre.MustCompile(`^\s*-\s+(\S.*)$`, "")
	blockContinuation  = jsre.MustCompile(`^(?:\s|-(?:\s|$))`, "")
	topLevelLine       = jsre.MustCompile(`^\S`, "")
	packagesKey        = jsre.MustCompile(`^(?:packages|'packages'|"packages")\s*:(?:\s+#.*)?$`, "")
	packagesKeyPrefix  = jsre.MustCompile(`^(?:packages|'packages'|"packages")\s*:`, "")
	quoteStart         = jsre.MustCompile(`^['"]`, "")
	whitespaceComment  = jsre.MustCompile(`\s#`, "")
	quotedBlockPattern = jsre.MustCompile(`^(?:"(?:[^"\\]|\\.)*"|'(?:[^']|'')*')(?=\s*(?:#|$))`, "")
)

func isPlainWorkspaceGlob(pattern string) bool {
	// YAML permits compact mappings as flow entries and resolves unquoted base-prefixed integers.
	if yamlSpecialGlob.Test(pattern) || yamlBasePrefixed.Test(pattern) {
		return false
	}
	return !yamlScalarGlob.Test(pattern)
}

// QuotedWorkspacePattern returns ok == false where TypeScript returns undefined.
func QuotedWorkspacePattern(value string) (string, bool) {
	if strings.HasPrefix(value, "'") {
		return strings.ReplaceAll(jskit.Slice(value, 1, -1), "''", "'"), true
	}
	var parsed string
	if err := json.Unmarshal([]byte(value), &parsed); err != nil {
		return "", false
	}
	return parsed, true
}

// StickyExec is `pattern.exec(text)` with lastIndex at a byte offset for a sticky pattern: the pattern is anchored
// with `^` and run on the rest of the text. It returns the match and the offset after it.
func StickyExec(pattern *jsre.Regexp, text string, offset int) (*jsre.Match, int) {
	match := pattern.Exec(text[offset:])
	if match == nil {
		return nil, offset
	}
	return match, offset + len(match.Groups[0])
}

func pnpmFlowPatterns(text string, filename string) []string {
	patterns := []string{}
	offset := 1
	for offset < len(text) {
		_, offset = StickyExec(flowSeparator, text, offset)
		if flowEnd.Test(text[offset:]) {
			return patterns
		}
		match, valueEnd := StickyExec(flowValue, text, offset)
		if match == nil {
			break
		}
		plain, isPlain := match.Group(1)
		var pattern string
		var found bool
		if isPlain {
			pattern, found = jskit.Trim(plain), true
		} else {
			pattern, found = QuotedWorkspacePattern(match.Groups[0])
		}
		if !found || jskit.Trim(pattern) == "" || (isPlain && !isPlainWorkspaceGlob(pattern)) {
			break
		}
		patterns = append(patterns, pattern)
		_, offset = StickyExec(flowSeparator, text, valueEnd)
		if offset < len(text) && text[offset] == ',' {
			offset++
		} else if offset >= len(text) || text[offset] != ']' {
			break
		}
	}
	throwError("Invalid packages flow sequence in " + filename + ". Use a list of non-empty workspace globs.")
	return nil
}

func pnpmBlockPattern(value string, filename string) string {
	if !quoteStart.Test(value) {
		comment := whitespaceComment.Exec(value)
		pattern := value
		if comment != nil {
			pattern = jskit.TrimEnd(value[:comment.Index])
		}
		if !isPlainWorkspaceGlob(pattern) {
			throwError("Invalid unquoted workspace glob in " + filename)
		}
		return pattern
	}
	quoted := quotedBlockPattern.Exec(value)
	pattern, found := "", false
	if quoted != nil {
		pattern, found = QuotedWorkspacePattern(quoted.Groups[0])
	}
	if !found || jskit.Trim(pattern) == "" {
		throwError("Invalid quoted workspace glob in " + filename)
	}
	return pattern
}

// Read only the top-level packages list, which may use either sequence layout.
func pnpmPatterns(text string, filename string) []string {
	if flow := pnpmFlowStart.Exec(text); flow != nil {
		return pnpmFlowPatterns(text[flow.Index+len(flow.Groups[0]):], filename)
	}
	unsupported := "Unsupported packages list in " + filename + `. Put each workspace glob on its own "- pattern" line under "packages:".`
	patterns := []string{}
	inPackages := false
	for line := range strings.SplitSeq(text, "\n") {
		content := jskit.TrimEnd(strings.TrimSuffix(line, "\r"))
		if jskit.Trim(content) == "" || strings.HasPrefix(jskit.Trim(content), "#") {
			continue
		}
		var item *jsre.Match
		if inPackages {
			item = blockItem.Exec(content)
		}
		if item != nil {
			pattern, _ := item.Group(1)
			if !strings.HasPrefix(pattern, "#") {
				patterns = append(patterns, pnpmBlockPattern(pattern, filename))
				continue
			}
		}
		if inPackages && blockContinuation.Test(content) {
			throwError(unsupported)
		} else if topLevelLine.Test(content) {
			inPackages = packagesKey.Test(content)
			if !inPackages && packagesKeyPrefix.Test(content) {
				throwError(unsupported)
			}
		}
	}
	return patterns
}

// PnpmPatternsIfValid reads optional authorship evidence without making malformed
// workspace configuration fatal to a scan of an individual source file.
func PnpmPatternsIfValid(text string) []string {
	var patterns []string
	caught(func() { patterns = pnpmPatterns(strings.TrimPrefix(text, "\uFEFF"), "pnpm-workspace.yaml") })
	return patterns
}

// isPatternList is `Array.isArray(value) && value.every(string with a non-blank text)`.
func isPatternList(value any) bool {
	list, isArray := value.([]any)
	if !isArray {
		return false
	}
	for _, pattern := range list {
		text, isString := pattern.(string)
		if !isString || jskit.Trim(text) == "" {
			return false
		}
	}
	return true
}

func patternList(patterns any, field string, filename string) []string {
	if !isPatternList(patterns) {
		throwError(field + " in " + filename + " must be an array of non-empty strings.")
	}
	list := patterns.([]any)
	result := make([]string, len(list))
	for index, pattern := range list {
		result[index] = pattern.(string)
	}
	return result
}
