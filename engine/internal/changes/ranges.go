// Package changes implements `--staged`, `--uncommitted`, and `--changed-since <ref>`
// git diff parsing, path unquoting, range overlap matching, and checker-specific
// changed-line filtering matching lib/shared/changed-lines.ts,
// lib/performance/cli/changed-lines.ts, and lib/maintainability/cli/changed-lines.ts.
package changes

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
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

	rest := diffText
	for {
		idx := strings.IndexByte(rest, '\n')
		var line string
		if idx < 0 {
			line = rest
		} else {
			line = strings.TrimSuffix(rest[:idx], "\r")
			rest = rest[idx+1:]
		}

		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHeader = true
			addedFile = false
			currentFile = ""
		case inHeader && (line == "new file mode 120000" || line == "new file mode 160000"):
			inHeader = false
		case inHeader && line == "--- /dev/null":
			addedFile = true
		case inHeader && (strings.HasPrefix(line, "rename to ") || strings.HasPrefix(line, "copy to ")):
			destination := UnquoteGitPath(line[strings.Index(line, " to ")+len(" to "):])
			if destination != "" {
				if _, exists := changes.Ranges[destination]; !exists {
					changes.Files = append(changes.Files, destination)
					changes.Ranges[destination] = []LineRange{}
				}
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

// Delete removes file from changes while preserving insertion order of remaining entries.
func (c *Changes) Delete(file string) {
	if _, exists := c.Ranges[file]; !exists {
		return
	}
	delete(c.Ranges, file)
	out := c.Files[:0]
	for _, f := range c.Files {
		if f != file {
			out = append(out, f)
		}
	}
	c.Files = out
}

// UnquoteGitPath unquotes a C-quoted git path, reassembling octal UTF-8 byte
// escapes with WHATWG UTF-8 decoding. Invalid escape sequences return name unchanged.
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
			val := (body[i+1]-'0')<<6 | (body[i+2]-'0')<<3 | (body[i+3] - '0')
			bytes = append(bytes, byte(val))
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
	return decodeUTF8WHATWG(bytes)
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

func normalizeUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return decodeUTF8WHATWG([]byte(s))
}

// decodeUTF8WHATWG decodes raw bytes into a valid UTF-8 string using the
// WHATWG Encoding Standard's "maximal subpart of an ill-formed subsequence"
// rules, matching Node.js Buffer.from(bytes).toString('utf8').
func decodeUTF8WHATWG(b []byte) string {
	var out strings.Builder
	out.Grow(len(b))
	var (
		codePoint  rune
		bytesSeen  int
		bytesNeed  int
		lowerBound byte = 0x80
		upperBound byte = 0xBF
	)
	for i := 0; i < len(b); i++ {
		byt := b[i]
		if bytesNeed == 0 {
			switch {
			case byt <= 0x7F:
				out.WriteByte(byt)
			case byt >= 0xC2 && byt <= 0xDF:
				bytesNeed = 1
				codePoint = rune(byt & 0x1F)
			case byt >= 0xE0 && byt <= 0xEF:
				if byt == 0xE0 {
					lowerBound = 0xA0
				}
				if byt == 0xED {
					upperBound = 0x9F
				}
				bytesNeed = 2
				codePoint = rune(byt & 0x0F)
			case byt >= 0xF0 && byt <= 0xF4:
				if byt == 0xF0 {
					lowerBound = 0x90
				}
				if byt == 0xF4 {
					upperBound = 0x8F
				}
				bytesNeed = 3
				codePoint = rune(byt & 0x07)
			default:
				out.WriteRune(utf8.RuneError)
			}
			continue
		}
		if byt < lowerBound || byt > upperBound {
			codePoint = 0
			bytesNeed = 0
			bytesSeen = 0
			lowerBound = 0x80
			upperBound = 0xBF
			out.WriteRune(utf8.RuneError)
			i--
			continue
		}
		lowerBound = 0x80
		upperBound = 0xBF
		codePoint = (codePoint << 6) | rune(byt&0x3F)
		bytesSeen++
		if bytesSeen != bytesNeed {
			continue
		}
		out.WriteRune(codePoint)
		codePoint = 0
		bytesNeed = 0
		bytesSeen = 0
	}
	if bytesNeed != 0 {
		out.WriteRune(utf8.RuneError)
	}
	return out.String()
}
