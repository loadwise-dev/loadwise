package agentcmd

// A scan's usage error reaches the MCP client with local absolute paths made relative to the project or removed.

import (
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const hiddenPath = "<path>"

// absoluteStart is where an absolute path can begin: a drive, a network share, a file URL or a slash that starts a word.
var absoluteStart = regexp.MustCompile(`(?i)(?:file:/+)?(?:\b[a-z]:[\\/]|\\\\[^\\/\s]+[\\/])|file:/+|(?:^|[\s'"(=\[<,;:])(/[^\s/'"])`)

// pathEnd is where an unquoted path is taken to end. A path may hold spaces, so more than the path can be removed,
// never less.
var pathEnd = regexp.MustCompile(`["'\n\r<>|]|: |, | \(|\. |\.$`)

// usageFailure is message for the client when it is a known usage error, else an error for the server log alone.
func usageFailure(message, directory string) error {
	if strings.Contains(message, checkrun.UnexpectedErrorNote) || !checkrun.IsExpectedFailure(message) {
		return errors.New(message)
	}
	return scopeError(text.TerminalSafe(withoutLocalPaths(message, directory)))
}

// withoutLocalPaths makes paths inside the project relative to it and replaces every other absolute path.
func withoutLocalPaths(message, directory string) string {
	roots := []string{directory}
	if real, err := observed.Realpath(directory); err == nil {
		roots = append(roots, real)
	}
	var spellings []string
	for _, root := range roots {
		root = strings.TrimRight(root, `\/`)
		if root == "" || filepath.VolumeName(root) == root {
			continue
		}
		spellings = append(spellings, root, filepath.ToSlash(root), strings.ReplaceAll(root, `\`, `\\`))
	}
	// The longest first, so that a doubled separator is not half replaced.
	slices.SortFunc(spellings, func(left, right string) int { return len(right) - len(left) })
	for _, spelling := range spellings {
		message = relativeTo(message, spelling)
	}
	return hideAbsolutePaths(message)
}

// relativeTo drops root and its separator before what follows, and writes "." for root alone. A longer name that only
// starts like root is left for hideAbsolutePaths.
func relativeTo(message, root string) string {
	pattern := regexp.QuoteMeta(root)
	if runtime.GOOS == "windows" {
		pattern = "(?i)" + pattern
	}
	matcher := regexp.MustCompile(pattern)
	var result strings.Builder
	for {
		found := matcher.FindStringIndex(message)
		if found == nil {
			result.WriteString(message)
			return result.String()
		}
		rest := message[found[1]:]
		switch {
		case strings.HasPrefix(rest, `\\`):
			result.WriteString(message[:found[0]])
			rest = rest[2:]
		case strings.HasPrefix(rest, `\`) || strings.HasPrefix(rest, "/"):
			result.WriteString(message[:found[0]])
			rest = rest[1:]
		case rest == "" || strings.ContainsRune("\"' :;,)]\r\n", rune(rest[0])) || rest == ".":
			result.WriteString(message[:found[0]] + ".")
		default:
			result.WriteString(message[:found[1]])
		}
		message = rest
	}
}

func hideAbsolutePaths(message string) string {
	var result strings.Builder
	for {
		found := absoluteStart.FindStringSubmatchIndex(message)
		if found == nil {
			result.WriteString(message)
			return result.String()
		}
		start := found[0]
		// The POSIX form matched the character before the slash too.
		if found[2] >= 0 {
			start = found[2]
		}
		result.WriteString(message[:start])
		rest := message[start:]
		end := len(rest)
		if start := len(result.String()); start > 0 && strings.ContainsRune(`"'`, rune(result.String()[start-1])) {
			if quote := strings.IndexByte(rest, result.String()[start-1]); quote >= 0 {
				end = quote
			}
		} else if stop := pathEnd.FindStringIndex(rest); stop != nil {
			end = stop[0]
		}
		result.WriteString(hiddenPath)
		message = rest[end:]
	}
}
