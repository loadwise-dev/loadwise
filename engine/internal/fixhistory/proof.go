package fixhistory

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// FileUpdate is one file a fix run changed; a nil Before is a file it created. File is a resolved absolute path.
type FileUpdate struct {
	File   string
	Before *string
	After  string
}

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func withinProject(root, relative string) bool {
	if relative == "" || filepath.IsAbs(relative) || strings.ContainsAny(relative, "\\\x00") ||
		(runtime.GOOS == "windows" && strings.Contains(relative, ":")) {
		return false
	}
	for part := range strings.SplitSeq(relative, "/") {
		if part == "" || part == ".." || part == "." || strings.ToLower(part) == ".git" {
			return false
		}
	}
	return true
}

// undoEdit is the one replacement that turns after back into before, in UTF-16 offsets as the TypeScript CLI reads
// them. It never splits a surrogate pair, which the TypeScript CLI may do and a Go string cannot hold.
func undoEdit(before, after string) *jsv.Object {
	start := 0
	for start < len(before) && start < len(after) && before[start] == after[start] {
		start++
	}
	for start > 0 && start < len(before) && !utf8.RuneStart(before[start]) {
		start--
	}
	suffix := 0
	for suffix < len(before)-start && suffix < len(after)-start && before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	for suffix > 0 && !utf8.RuneStart(before[len(before)-suffix]) {
		suffix--
	}
	return jsv.NewObject(
		jsv.Member{Key: "start", Value: jskit.Length(before[:start])},
		jsv.Member{Key: "end", Value: jskit.Length(after[:len(after)-suffix])},
		jsv.Member{Key: "original", Value: before[start : len(before)-suffix]},
		jsv.Member{Key: "beforeHash", Value: digest(before)},
	)
}

// reversalProof is the evidence `fix --undo` checks before it restores a run's files.
func reversalProof(directory string, updates []FileUpdate) (*jsv.Object, error) {
	root, err := fixwrite.RealTarget(directory)
	if err != nil {
		return nil, err
	}
	files := []any{}
	for _, update := range updates {
		relative, err := filepath.Rel(root, update.File)
		if err != nil {
			relative = update.File
		}
		relative = system.ToPosixPath(relative)
		real, err := fixwrite.RealTarget(update.File)
		if err != nil {
			return nil, err
		}
		if !withinProject(root, relative) || real != update.File {
			return nil, errors.New("Cannot record reversal evidence outside this project: " + update.File)
		}
		target := jsv.NewObject(
			jsv.Member{Key: "file", Value: relative},
			jsv.Member{Key: "afterHash", Value: digest(update.After)},
		)
		if update.Before == nil {
			target.Set("kind", "created")
		} else {
			target.Set("kind", "updated")
			target.Set("edit", undoEdit(*update.Before, update.After))
		}
		files = append(files, target)
	}
	return jsv.NewObject(
		jsv.Member{Key: "version", Value: 1},
		jsv.Member{Key: "files", Value: files},
		jsv.Member{Key: "manifestHash", Value: digest(jsv.MustStringify(files, 0))},
	), nil
}
