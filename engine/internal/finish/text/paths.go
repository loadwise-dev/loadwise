package text

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// pathFlavor resolves paths as Node's path module does on win32 or POSIX, without touching the file system.
type pathFlavor struct{ windows bool }

func (p pathFlavor) isSeparator(character byte) bool {
	return character == '/' || (p.windows && character == '\\')
}

// volume returns a win32 drive prefix ("C:"), or "".
func (p pathFlavor) volume(path string) string {
	if p.windows && len(path) >= 2 && path[1] == ':' && isASCIILetter(path[0]) {
		return path[:2]
	}
	return ""
}

func isASCIILetter(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

// IsAbsolute is path.isAbsolute.
func (p pathFlavor) isAbsolute(path string) bool {
	if path == "" {
		return false
	}
	if p.isSeparator(path[0]) {
		return true
	}
	volume := p.volume(path)
	return volume != "" && len(path) > 2 && p.isSeparator(path[2])
}

// split returns the volume and the normalized segments of an absolute path.
func (p pathFlavor) split(path string) (string, []string) {
	volume := p.volume(path)
	var segments []string
	start := len(volume)
	for index := start; index <= len(path); index++ {
		if index < len(path) && !p.isSeparator(path[index]) {
			continue
		}
		switch segment := path[start:index]; segment {
		case "", ".":
		case "..":
			if len(segments) > 0 {
				segments = segments[:len(segments)-1]
			}
		default:
			segments = append(segments, segment)
		}
		start = index + 1
	}
	return volume, segments
}

// resolve is path.resolve(base, target) for an absolute base.
func (p pathFlavor) resolve(base, target string) string {
	joined := base + "/" + target
	switch {
	case p.isAbsolute(target) && (p.volume(target) != "" || !p.windows):
		joined = target
	case p.isAbsolute(target):
		joined = p.volume(base) + target
	}
	volume, segments := p.split(joined)
	separator := "/"
	if p.windows {
		separator = `\`
	}
	return volume + separator + strings.Join(segments, separator)
}

// relativePosix is relativePosix(from, to) for absolute paths: path.relative with forward slashes.
func (p pathFlavor) relativePosix(from, to string) string {
	fromVolume, fromSegments := p.split(from)
	toVolume, toSegments := p.split(to)
	same := func(left, right string) bool {
		if p.windows {
			return jskit.ToLowerCase(left) == jskit.ToLowerCase(right)
		}
		return left == right
	}
	if !same(fromVolume, toVolume) {
		return toVolume + "/" + strings.Join(toSegments, "/")
	}
	common := 0
	for common < len(fromSegments) && common < len(toSegments) && same(fromSegments[common], toSegments[common]) {
		common++
	}
	parts := make([]string, 0, len(fromSegments)-common+len(toSegments)-common)
	for range fromSegments[common:] {
		parts = append(parts, "..")
	}
	parts = append(parts, toSegments[common:]...)
	return strings.Join(parts, "/")
}

var plainArgument = regexp.MustCompile(`(?i)^[a-z0-9_./:-][a-z0-9_./:@-]*$`)

// QuoteArgument is quoteArgument: copyable CLI arguments quoted for PowerShell on Windows and a POSIX shell
// elsewhere.
func QuoteArgument(argument string, windows bool) string {
	if plainArgument.MatchString(argument) {
		return argument
	}
	if !windows {
		return "'" + strings.ReplaceAll(argument, "'", `'\''`) + "'"
	}
	var escaped strings.Builder
	for _, character := range argument {
		// PowerShell also treats typographic single quotes as string delimiters.
		if character == '\'' || (character >= 0x2018 && character <= 0x201B) {
			escaped.WriteByte('\'')
		}
		escaped.WriteRune(character)
	}
	return "'" + escaped.String() + "'"
}

// OptionArguments is optionArguments: parseArgs treats a separate token starting with a dash as another option.
func OptionArguments(flag, value string) []string {
	if strings.HasPrefix(value, "-") {
		return []string{flag + "=" + value}
	}
	return []string{flag, value}
}

// extname is path.extname.
func (p pathFlavor) extname(path string) string {
	base := path
	for index := len(path) - 1; index >= 0; index-- {
		if p.isSeparator(path[index]) {
			base = path[index+1:]
			break
		}
	}
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || base == ".." {
		return ""
	}
	return base[dot:]
}
