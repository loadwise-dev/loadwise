// Package agentinit is what `loadwise agent init` writes: the project instructions, the agent edit hooks, the MCP
// server entries and the git pre-commit hook. It edits files people own, so it refuses what it cannot write back
// unchanged.
package agentinit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tomledit"
)

const toolName = "loadwise"

const notUTF8Reason = "it is not UTF-8 text; left unchanged."

// Failure is an error and whether it is a mistake in what was asked, which gets no unexpected-error note.
type Failure struct {
	Message  string
	Expected bool
}

func (failure Failure) Error() string { return failure.Message }

func mistake(message string) error { return Failure{message, true} }

func refusal(message string) error { return Failure{message, false} }

var errNotUTF8 = errors.New("not UTF-8")

// readUserText reads a user's file that may be rewritten: exists is false when there is none, and errNotUTF8 is
// returned for one in UTF-16 or a legacy code page, because writing it back as text would destroy its characters.
func readUserText(filename string) (text string, exists bool, err error) {
	content, err := observed.ReadFile(filename)
	if err != nil {
		if system.ErrorCode(err) == "ENOENT" {
			return "", false, nil
		}
		if info, statErr := observed.Stat(filename); statErr == nil && info.IsDir() {
			return "", false, errors.New("EISDIR: illegal operation on a directory, read")
		}
		return "", false, err
	}
	if !utf8.Valid(content) {
		return "", true, errNotUTF8
	}
	return string(content), true, nil
}

// readEditable is readUserText for a file whose being unreadable fails the command.
func readEditable(filename string) (string, bool, error) {
	text, exists, err := readUserText(filename)
	if errors.Is(err, errNotUTF8) {
		return "", true, mistake(filename + ": " + notUTF8Reason)
	}
	return text, exists, err
}

// PathExists is fs.existsSync.
func PathExists(filename string) bool {
	_, err := observed.Stat(filename)
	return err == nil
}

// relativePath is path.relative(from, to) on the platform's separators.
func relativePath(from, to string) string {
	relative, err := filepath.Rel(from, to)
	if err != nil {
		return filepath.Clean(to)
	}
	if relative == "." {
		return ""
	}
	return relative
}

// samePath reports that path.relative(first, second) is empty.
func samePath(first, second string) bool { return relativePath(first, second) == "" }

// leavesRoot reports a relative path that does not stay below its base.
func leavesRoot(relative string) bool {
	return relative == "" || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) ||
		isAbsolute(relative)
}

// isAbsolute is path.isAbsolute, which on Windows also accepts a leading separator without a drive.
func isAbsolute(path string) bool {
	if os.PathSeparator == '\\' {
		return nodepath.Win32.IsAbsolute(path)
	}
	return nodepath.Posix.IsAbsolute(path)
}

// makeDirectories is fs.mkdirSync(directory, { recursive: true }). A file in the way is named by the Node code its
// callers look for.
func makeDirectories(directory string) error {
	err := os.MkdirAll(directory, 0o777)
	if err == nil {
		return nil
	}
	if info, statErr := observed.Stat(directory); statErr == nil && !info.IsDir() {
		return blockedByFile{"EEXIST: file already exists, mkdir '" + directory + "'"}
	}
	for parent := filepath.Dir(directory); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		if info, statErr := observed.Stat(parent); statErr == nil && !info.IsDir() {
			return blockedByFile{"ENOTDIR: not a directory, mkdir '" + directory + "'"}
		}
	}
	return err
}

type blockedByFile struct{ message string }

func (blocked blockedByFile) Error() string { return blocked.message }

// lstatIfPresent is lstat with throwIfNoEntry false.
func lstatIfPresent(filename string) (fs.FileInfo, error) {
	info, err := observed.Lstat(filename)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

// blockRange is one managed block of a text.
type blockRange struct{ start, end int }

type markers struct{ start, end string }

// blockRanges finds the blocks. One ends at its end marker only when no other start marker comes first; a start marker
// that lost its end marker covers just its own line, since the text after it may be the user's.
func blockRanges(text string, pair markers) []blockRange {
	starts := []int{}
	for from := 0; from < len(text); {
		found := strings.Index(text[from:], pair.start)
		if found < 0 {
			break
		}
		starts = append(starts, from+found)
		from += found + 1
	}
	ranges := []blockRange{}
	for index, start := range starts {
		nextStart := len(text)
		if index+1 < len(starts) {
			nextStart = starts[index+1]
		}
		end := strings.Index(text[start:], pair.end)
		switch {
		case end >= 0 && start+end < nextStart:
			ranges = append(ranges, blockRange{start, start + end + len(pair.end)})
		default:
			lineEnd := strings.IndexByte(text[start:], '\n')
			if lineEnd < 0 {
				ranges = append(ranges, blockRange{start, len(text)})
			} else {
				ranges = append(ranges, blockRange{start, start + lineEnd})
			}
		}
	}
	return ranges
}

// joinAround joins the text around a removed block, keeping the wider of the two line breaks so no blank-line gap is
// left.
func joinAround(before, after string) string {
	prefix := tomledit.WithoutTrailingLineFeeds(before)
	trailing := before[len(prefix):]
	rest := after
	for {
		switch {
		case strings.HasPrefix(rest, "\n"):
			rest = rest[1:]
			continue
		case strings.HasPrefix(rest, "\r\n"):
			rest = rest[2:]
			continue
		}
		break
	}
	leading := after[:len(after)-len(rest)]
	if rest == "" {
		switch {
		case before == "":
			return ""
		case strings.HasSuffix(trailing, "\r\n"):
			return prefix + "\r\n"
		}
		return prefix + "\n"
	}
	if before == "" {
		return rest
	}
	if len(trailing) > len(leading) {
		return prefix + trailing + rest
	}
	return prefix + leading + rest
}

// replaceBlocks puts block where the first managed block was and removes the others, all of them when block is nil.
// found is false when the text holds no managed block.
func replaceBlocks(text string, pair markers, block *string) (result string, found bool) {
	ranges := blockRanges(text, pair)
	if len(ranges) == 0 {
		return text, false
	}
	result = text
	// Removing from the end keeps the offsets of the earlier blocks valid.
	for _, other := range slices.Backward(ranges[1:]) {
		result = joinAround(result[:other.start], result[other.end:])
	}
	first := ranges[0]
	if block == nil {
		return joinAround(result[:first.start], result[first.end:]), true
	}
	return result[:first.start] + *block + result[first.end:], true
}
