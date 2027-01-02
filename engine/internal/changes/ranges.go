// Package changes implements `--staged`, `--uncommitted`, and `--changed-since <ref>` git diff parsing, path unquoting,
// range overlap matching, and checker-specific changed-line filtering.
package changes

import (
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// LineRange is [Start, End] on the new side; End == math.MaxInt means "to the end of the file" (JS Infinity).
type LineRange struct{ Start, End int }

// Changes keeps JS Map insertion order: Files lists keys in first-insertion order.
type Changes struct {
	Files  []string
	Ranges map[string][]LineRange
}

// WholeFile returns the range representing every line in a newly added or untracked file.
func WholeFile() []LineRange {
	return []LineRange{{Start: 1, End: math.MaxInt}}
}

var hunkHeader = regexp.MustCompile(`^@@ -[0-9]+(?:,[0-9]+)? \+([0-9]+)(?:,([0-9]+))? @@`)

var maxIntPlusOne = math.Ldexp(1, strconv.IntSize-1)

var quotedEscapes = map[byte]byte{
	'a':  7,
	'b':  8,
	't':  9,
	'n':  10,
	'v':  11,
	'f':  12,
	'r':  13,
	'"':  34,
	'\\': 92,
}

// ParseChangedRanges parses a unified git diff and returns added/modified line
// ranges per new-side file path in JS Map insertion order.
func ParseChangedRanges(diffText string) Changes {
	diffText = normalizeUTF8(diffText)
	changes := Changes{
		Ranges: make(map[string][]LineRange),
	}
	inHeader := true
	addedFile := false
	currentFile := ""
	diffHeader := ""
	renameTarget := ""

	rest := diffText
	for {
		idx := strings.IndexByte(rest, '\n')
		var line string
		if idx < 0 {
			line = rest
		} else {
			line = rest[:idx]
			rest = rest[idx+1:]
		}
		line = strings.TrimSuffix(line, "\r")

		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHeader = true
			addedFile = false
			currentFile = ""
			diffHeader = line[len("diff --git "):]
			renameTarget = ""
		case inHeader && (line == "new file mode 120000" || line == "new file mode 160000"):
			inHeader = false
		case inHeader && strings.HasPrefix(line, "new file mode 100"):
			// Empty additions have no +++ line. Keep their path for file-level checks.
			// A later text or binary header replaces the empty ranges.
			if file := addedFilePath(diffHeader); isCheckedCode(file) {
				setFile(&changes, file, []LineRange{})
			}
		case inHeader && line == "--- /dev/null":
			addedFile = true
		case inHeader && (strings.HasPrefix(line, "rename to ") || strings.HasPrefix(line, "copy to ")):
			destination := UnquoteGitPath(line[strings.Index(line, " to ")+len(" to "):])
			if destination != "" {
				renameTarget = destination
				if _, exists := changes.Ranges[destination]; !exists {
					changes.Files = append(changes.Files, destination)
					changes.Ranges[destination] = []LineRange{}
				}
			}
		// Git prints no hunks for a file it takes for binary, such as UTF-16 source or one marked `-diff`, which the
		// scan still reads: every line of it counts.
		case inHeader && strings.HasPrefix(line, "Binary files ") && strings.HasSuffix(line, " differ"):
			file := renameTarget
			if file == "" {
				file = binaryNewSidePath(line, diffHeader)
			}
			if isCheckedCode(file) {
				setFile(&changes, file, WholeFile())
			}
		case inHeader && strings.HasPrefix(line, "+++ "):
			currentFile = newSidePath(line)
			if currentFile != "" && addedFile {
				setFile(&changes, currentFile, WholeFile())
			}
		case strings.HasPrefix(line, "@@"):
			inHeader = false
			match := hunkHeader.FindStringSubmatch(line)
			if match == nil || currentFile == "" || addedFile {
				break
			}
			start := parseJSNumber(match[1])
			count := 1.0
			if match[2] != "" {
				count = parseJSNumber(match[2])
			}
			if count == 0 {
				break
			}
			rng := LineRange{
				Start: clampFloatToInt(start),
				End:   clampFloatToInt(start + count - 1),
			}
			if list, exists := changes.Ranges[currentFile]; exists {
				changes.Ranges[currentFile] = append(list, rng)
			} else {
				changes.Files = append(changes.Files, currentFile)
				changes.Ranges[currentFile] = []LineRange{rng}
			}
		}

		if idx < 0 {
			break
		}
	}
	return changes
}

// OverlapsChangedRange reports whether [firstLine, lastLine] overlaps any range in ranges.
func OverlapsChangedRange(ranges []LineRange, firstLine, lastLine int) bool {
	for _, r := range ranges {
		if firstLine <= r.End && lastLine >= r.Start {
			return true
		}
	}
	return false
}

// DeleteWhere removes every file drop accepts, preserving the insertion order of the rest. It is one pass: a renamed
// directory lists tens of thousands of files to drop.
func (c *Changes) DeleteWhere(drop func(file string) bool) {
	kept := c.Files[:0]
	for _, file := range c.Files {
		if drop(file) {
			delete(c.Ranges, file)
			continue
		}
		kept = append(kept, file)
	}
	c.Files = kept
}

// UnquoteGitPath unquotes a C-quoted git path, reassembling octal UTF-8 byte
// escapes. Invalid escape sequences and bytes that are not UTF-8 return name unchanged.
func UnquoteGitPath(name string) string {
	name = normalizeUTF8(name)
	if len(name) < 2 || name[0] != '"' || name[len(name)-1] != '"' {
		return name
	}
	body := name[1 : len(name)-1]
	bytes := make([]byte, 0, len(body))
	for i := 0; i < len(body); {
		if body[i] != '\\' {
			_, size := utf8.DecodeRuneInString(body[i:])
			bytes = append(bytes, body[i:i+size]...)
			i += size
		} else if i+3 < len(body) && isOctalDigit(body[i+1]) && isOctalDigit(body[i+2]) && isOctalDigit(body[i+3]) {
			if body[i+1] > '3' {
				return name
			}
			val := (body[i+1]-'0')<<6 | (body[i+2]-'0')<<3 | (body[i+3] - '0')
			bytes = append(bytes, val)
			i += 4
		} else if i+1 < len(body) {
			b, ok := quotedEscapes[body[i+1]]
			if !ok {
				return name
			}
			bytes = append(bytes, b)
			i += 2
		} else {
			return name
		}
	}
	// Decoding other bytes would name a different file.
	if !utf8.Valid(bytes) {
		return name
	}
	return string(bytes)
}

// Git repeats the same path on both sides of an addition, even if it contains " b/".
func addedFilePath(header string) string {
	middle := len(header) / 2
	if len(header)%2 == 0 || header[middle] != ' ' {
		return ""
	}
	oldSide := UnquoteGitPath(header[:middle])
	newSide := UnquoteGitPath(header[middle+1:])
	if !strings.HasPrefix(oldSide, "a/") || !strings.HasPrefix(newSide, "b/") || oldSide[2:] != newSide[2:] {
		return ""
	}
	return newSide[2:]
}

func newSidePath(headerLine string) string {
	raw := headerLine[len("+++ "):]
	before, _, _ := strings.Cut(raw, "\t")
	name := UnquoteGitPath(before)
	if name == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(name, "b/")
}

// The all-files checkers also parse frontend markup and server templates outside the source-only pathspecs.
var binaryMarkup = regexp.MustCompile(`(?i)\.(?:html?(?:\.(?:jinja2?|j2))?|astro|ejs|eta|handlebars|hbs|jade|mustache|njk|nunjucks|pug)$`)

// Match the config names checked by maintainability's tsconfig-strict-disabled rule.
var binaryTSConfig = regexp.MustCompile(`(?i)(?:^|/)tsconfig(?:[._-][\w-]+)*\.json$`)

// isCheckedCode reports a file a checker parses as code; an image or another real binary stays left out.
func isCheckedCode(file string) bool {
	return isSourceInput(file) || markupSuffixPattern.MatchString(file) || binaryMarkup.MatchString(file) ||
		binaryTSConfig.MatchString(file) || slices.Contains(nonJsMaintExtensions, strings.ToLower(filepath.Ext(file)))
}

// binaryNewSidePath is the new-side path of "Binary files a/old and b/new differ".
// When diffHeader (from "diff --git <old> <new>") is available, it disambiguates
// paths that themselves contain " and b/".
func binaryNewSidePath(line string, diffHeader string) string {
	sides := strings.TrimSuffix(line, " differ")
	if newSide, ok := strings.CutPrefix(sides, "Binary files /dev/null and "); ok {
		return strings.TrimPrefix(UnquoteGitPath(newSide), "b/")
	}
	body, hasPrefix := strings.CutPrefix(sides, "Binary files ")
	if hasPrefix && diffHeader != "" {
		for offset := 0; offset < len(body); {
			rel := strings.Index(body[offset:], " and ")
			if rel < 0 {
				break
			}
			split := offset + rel
			oldSide := body[:split]
			newSide := body[split+len(" and "):]
			if (strings.HasPrefix(newSide, "b/") || strings.HasPrefix(newSide, `"b/`)) && oldSide+" "+newSide == diffHeader {
				return strings.TrimPrefix(UnquoteGitPath(newSide), "b/")
			}
			offset = split + len(" and ")
		}
	}
	start := max(strings.LastIndex(sides, " and b/"), strings.LastIndex(sides, ` and "b/`))
	if start < 0 {
		return ""
	}
	return strings.TrimPrefix(UnquoteGitPath(sides[start+len(" and "):]), "b/")
}

func setFile(c *Changes, file string, ranges []LineRange) {
	if _, exists := c.Ranges[file]; !exists {
		c.Files = append(c.Files, file)
	}
	c.Ranges[file] = ranges
}

func isOctalDigit(b byte) bool {
	return b >= '0' && b <= '7'
}

func parseJSNumber(digits string) float64 {
	// ParseFloat returns +Inf (with ErrRange) on overflow above float64 max,
	// matching JS Number(digits). All inputs match [0-9]+.
	f, _ := strconv.ParseFloat(digits, 64)
	return f
}

func clampFloatToInt(f float64) int {
	if math.IsInf(f, 1) || f >= maxIntPlusOne {
		return math.MaxInt
	}
	if f <= 0 {
		return 0
	}
	return int(f)
}

func normalizeUTF8(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	return system.DecodeUTF8([]byte(text))
}
