package agentcmd

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const maxReportBytes = 16 * 1024 * 1024

var receiptIDPattern = regexp.MustCompile(`^run-\d+-[a-zA-Z0-9]{6}$`)

func hasParentSegment(directory string) bool {
	separators := "/"
	if runtime.GOOS == "windows" {
		separators = `\/`
	}
	parts := strings.FieldsFunc(directory, func(character rune) bool { return strings.ContainsRune(separators, character) })
	return slices.Contains(parts, "..")
}

func isAbsolutePath(path string) bool {
	if runtime.GOOS == "windows" {
		return nodepath.Win32.IsAbsolute(path)
	}
	return nodepath.Posix.IsAbsolute(path)
}

func isPlainAbsolute(value jsv.Value) bool {
	path, ok := value.(string)
	return ok && !strings.ContainsRune(path, 0) && isAbsolutePath(path)
}

// reviewDirectory is the folder of a well-formed review event.
func reviewDirectory(value jsv.Value) (string, bool) {
	event, ok := value.(*jsv.Object)
	if !ok {
		return "", false
	}
	version, _ := event.Number("version")
	command := event.Str("command")
	directory := event.Get("directory")
	cwd := event.Get("cwd")
	if version != 1 || (command != "check" && command != "fix") || !isPlainAbsolute(directory) ||
		hasParentSegment(event.Str("directory")) || (!jsv.IsUndefined(cwd) && !isPlainAbsolute(cwd)) ||
		event.Object("report") == nil {
		return "", false
	}
	return event.Str("directory"), true
}

func isPrivate(file string, info fs.FileInfo) bool {
	return !fixhistory.IsLink(file) && ownedAndClosed(info)
}

// ignorable is a receipt that was removed or replaced between listing and reading.
func ignorable(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP)
}

// pendingReceipt is the path of one saved report that belongs to this inbox, or "".
func pendingReceipt(inbox fixhistory.Storage, name string) (string, error) {
	envelope := filepath.Join(inbox.Directory, name)
	receipt := filepath.Join(envelope, "report.json")
	parent, err := observed.Lstat(envelope)
	if err != nil {
		return "", err
	}
	if !parent.IsDir() || !isPrivate(envelope, parent) {
		return "", nil
	}
	info, err := observed.Lstat(receipt)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || !isPrivate(receipt, info) || info.Size() > maxReportBytes {
		return "", nil
	}
	if links, err := fixhistory.LinkCount(receipt); err != nil || links != 1 {
		return "", err
	}
	text, err := readSame(receipt, info)
	if err != nil || text == nil {
		return "", err
	}
	event, err := jsv.Parse(string(text))
	if err != nil {
		return "", nil
	}
	directory, ok := reviewDirectory(event)
	if !ok {
		return "", nil
	}
	real, err := fixhistory.RealPath(directory)
	if err != nil {
		return "", err
	}
	// Workspace packages can share the repository inbox, but never cross a nested Git root.
	if !slices.Contains(fixhistory.HistoryCandidates(fixhistory.FindProjectRoot(real)), inbox.Root) {
		return "", nil
	}
	return receipt, nil
}

// readSame reads the file that was inspected, or nothing when another took its place.
func readSame(file string, inspected fs.FileInfo) ([]byte, error) {
	handle, err := observed.OpenNonBlocking(file)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	opened, err := handle.Stat()
	if err != nil || !os.SameFile(inspected, opened) {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(handle, maxReportBytes+1))
}

// pendingReviews lists the saved handoff reports of the project at directory, by age.
func pendingReviews(directory string) ([]string, error) {
	project, err := fixhistory.RealPath(directory)
	if err != nil {
		return nil, err
	}
	inboxes, err := fixhistory.Existing(project, fixhistory.PendingSuffix)
	if err != nil {
		return nil, err
	}
	receipts := []string{}
	for _, inbox := range inboxes {
		entries, err := observed.ReadDir(inbox.Directory)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !receiptIDPattern.MatchString(entry.Name()) {
				continue
			}
			receipt, err := pendingReceipt(inbox, entry.Name())
			if err != nil && !ignorable(err) {
				return nil, err
			}
			if receipt != "" {
				receipts = append(receipts, receipt)
			}
		}
	}
	slices.SortStableFunc(receipts, func(left, right string) int {
		return jskit.LocaleCompare(filepath.Base(filepath.Dir(left)), filepath.Base(filepath.Dir(right)))
	})
	return receipts, nil
}
