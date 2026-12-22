package workspace

import (
	"encoding/json"
	"errors"
	"io/fs"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// readText is lib/shared/workspace-manifest.ts readText: false for a missing file, a throw for an unreadable one.
func readText(filename string) (string, bool) {
	data, err := observed.ReadFile(filename)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false
		}
		throw(err.Error())
	}
	return strings.TrimPrefix(string(data), "\uFEFF"), true
}

// readJSON is readJson of workspace-manifest.ts: nil for a missing file or a JSON value that is not an object.
func (cache *files) readJSON(filename string) map[string]any {
	if known, ok := cache.manifests[filename]; ok {
		if known.err != "" {
			throw(known.err)
		}
		return known.value
	}
	var result manifestResult
	if message, thrown := thrownMessage(func() { result = parseManifest(filename) }); thrown {
		result = manifestResult{err: message}
	}
	cache.manifests[filename] = result
	if result.err != "" {
		throw(result.err)
	}
	return result.value
}

func parseManifest(filename string) manifestResult {
	text, found := readText(filename)
	if !found {
		return manifestResult{}
	}
	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return manifestResult{err: "Invalid JSON in " + filename}
	}
	object, isObject := parsed.(map[string]any)
	if !isObject {
		return manifestResult{}
	}
	return manifestResult{value: object}
}

func hasField(object map[string]any, field string) bool {
	_, found := object[field]
	return found
}

func (cache *files) hasWorkspaceDeclaration(root string) bool {
	return hasField(cache.readJSON(joinPath(root, "package.json")), "workspaces") ||
		cache.exists(joinPath(root, "pnpm-workspace.yaml")) ||
		cache.exists(joinPath(root, "lerna.json"))
}

var (
	yamlSpecialGlob    = jsre.MustCompile(`(?:^\?(?:[ \t]|$)|:(?:[ \t]|$))`, "")
	yamlBasePrefixed   = jsre.MustCompile(`^(?:0o[0-7]+|0x[0-9a-fA-F]+)$`, "")
	yamlScalarGlob     = jsre.MustCompile(`^(?:[!&*]|[-+]?(?:\.\d+|\d+(?:\.\d*)?)(?:e[-+]?\d+)?$|true$|false$|null$|~$)`, "i")
	flowSeparator      = jsre.MustCompile(`^(?:\s|#[^\r\n]*(?:\r?\n|$))*`, "")
	flowValue          = jsre.MustCompile(`^(?:"(?:[^"\\\r\n]|\\.)*"|'(?:[^'\r\n]|'')*'|([^\n\r,[\]{}"'#]+)(?=[,\]]|[\r\n]\s*[,\]]))`, "")
	flowEnd            = jsre.MustCompile(`^\][ \t]*(?:#[^\r\n]*)?(?:\r?\n|$)`, "")
	pnpmFlowStart      = jsre.MustCompile(`^packages[ \t]*:[ \t]*(?=\[)`, "m")
	blockItem          = jsre.MustCompile(`^\s*-\s+(\S.*)$`, "")
	topLevelLine       = jsre.MustCompile(`^\S`, "")
	packagesKey        = jsre.MustCompile(`^packages\s*:(?:\s+#.*)?$`, "")
	packagesKeyPrefix  = jsre.MustCompile(`^packages\s*:`, "")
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

func quotedWorkspacePattern(value string) (string, bool) {
	if strings.HasPrefix(value, "'") {
		return strings.ReplaceAll(jskit.Slice(value, 1, -1), "''", "'"), true
	}
	var parsed string
	if err := json.Unmarshal([]byte(value), &parsed); err != nil {
		return "", false
	}
	return parsed, true
}

// stickyExec runs an anchored pattern at a byte offset, as a sticky JavaScript regular expression does.
func stickyExec(pattern *jsre.Regexp, text string, offset int) (*jsre.Match, int) {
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
		_, offset = stickyExec(flowSeparator, text, offset)
		if flowEnd.Test(text[offset:]) {
			return patterns
		}
		match, valueEnd := stickyExec(flowValue, text, offset)
		if match == nil {
			break
		}
		plain, isPlain := match.Group(1)
		var pattern string
		var found bool
		if isPlain {
			pattern, found = jskit.Trim(plain), true
		} else {
			pattern, found = quotedWorkspacePattern(match.Groups[0])
		}
		if !found || jskit.Trim(pattern) == "" || (isPlain && !isPlainWorkspaceGlob(pattern)) {
			break
		}
		patterns = append(patterns, pattern)
		_, offset = stickyExec(flowSeparator, text, valueEnd)
		if offset < len(text) && text[offset] == ',' {
			offset++
		} else if offset >= len(text) || text[offset] != ']' {
			break
		}
	}
	throw("Invalid packages flow sequence in " + filename + ". Use a list of non-empty workspace globs.")
	return nil
}

func pnpmBlockPattern(value string, filename string) string {
	if !quoteStart.Test(value) {
		pattern := value
		if comment := whitespaceComment.Exec(value); comment != nil {
			pattern = jskit.TrimEnd(value[:comment.Index])
		}
		if !isPlainWorkspaceGlob(pattern) {
			throw("Invalid unquoted workspace glob in " + filename)
		}
		return pattern
	}
	pattern, found := "", false
	if quoted := quotedBlockPattern.Exec(value); quoted != nil {
		pattern, found = quotedWorkspacePattern(quoted.Groups[0])
	}
	if !found || jskit.Trim(pattern) == "" {
		throw("Invalid quoted workspace glob in " + filename)
	}
	return pattern
}

// pnpmPatterns reads only the top-level packages list, which may use either sequence layout.
func pnpmPatterns(text string, filename string) []string {
	if flow := pnpmFlowStart.Exec(text); flow != nil {
		return pnpmFlowPatterns(text[flow.Index+len(flow.Groups[0]):], filename)
	}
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
			patterns = append(patterns, pnpmBlockPattern(pattern, filename))
		} else if topLevelLine.Test(content) {
			inPackages = packagesKey.Test(content)
			if !inPackages && packagesKeyPrefix.Test(content) {
				throw("Unsupported packages list in " + filename + `. Put each workspace glob on its own "- pattern" line under "packages:".`)
			}
		}
	}
	return patterns
}

func patternList(patterns any, field string, filename string) []string {
	list, isArray := patterns.([]any)
	result := make([]string, 0, len(list))
	for _, pattern := range list {
		text, isString := pattern.(string)
		if !isString || jskit.Trim(text) == "" {
			isArray = false
			break
		}
		result = append(result, text)
	}
	if !isArray {
		throw(field + " in " + filename + " must be an array of non-empty strings.")
	}
	return result
}
