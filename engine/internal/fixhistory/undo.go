package fixhistory

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

var (
	digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

	errUnsupportedProof = errors.New("This receipt lacks supported reversal evidence.")
	errInvalidProof     = errors.New("This receipt contains invalid reversal evidence.")
	errInvalidInverse   = errors.New("This receipt contains an invalid inverse edit.")
)

// inverse is a recorded undoEdit.
type inverse struct {
	start, end           int
	original, beforeHash string
}

func readInverse(edit *jsv.Object) (*inverse, error) {
	if edit == nil {
		return nil, errInvalidInverse
	}
	start, hasStart := edit.Int("start")
	end, hasEnd := edit.Int("end")
	original, hasOriginal := edit.String("original")
	beforeHash := edit.Str("beforeHash")
	if !hasStart || !hasEnd || start < 0 || end < start || !hasOriginal || !digestPattern.MatchString(beforeHash) {
		return nil, errInvalidInverse
	}
	return &inverse{start, end, original, beforeHash}, nil
}

// byteOffset turns a UTF-16 offset into a byte offset. split is true for one between the halves of a surrogate pair,
// and ok is false past the end of the text.
func byteOffset(text string, units int) (offset int, split, ok bool) {
	passed := 0
	for index, character := range text {
		if passed == units {
			return index, false, true
		}
		passed += utf16.RuneLen(character)
		if passed > units {
			return 0, true, true
		}
	}
	return len(text), false, passed == units
}

// splitsPair is true for an edit recorded by the TypeScript CLI that starts or ends inside a surrogate pair. Such an
// edit always shows in the current text: the other half of the pair is there.
func (edit *inverse) splitsPair(current string) bool {
	_, startSplit, _ := byteOffset(current, edit.start)
	_, endSplit, _ := byteOffset(current, edit.end)
	return startSplit || endSplit
}

func splitPairError(file string) error {
	return errors.New("This run was recorded with an edit inside a character of " + file +
		", which this version of Loadwise cannot undo safely. No files changed. Restore the file from version control.")
}

// undoTarget is one recorded file with its current text; a nil edit is a file the run created.
type undoTarget struct {
	name, file, afterHash string
	exists                bool
	current               *string
	edit                  *inverse
}

func undoTargetOf(root string, entry *jsv.Object) (*undoTarget, error) {
	if entry == nil || !withinProject(root, entry.Str("file")) || !digestPattern.MatchString(entry.Str("afterHash")) {
		return nil, errInvalidProof
	}
	name := entry.Str("file")
	target := &undoTarget{name: name, file: filepath.Join(root, filepath.FromSlash(name)), afterHash: entry.Str("afterHash")}
	real, err := fixwrite.RealTarget(target.file)
	if err != nil {
		return nil, err
	}
	linked := errors.New("Reversal target is duplicated or linked: " + name)
	if real != target.file {
		return nil, linked
	}
	info, err := observed.Lstat(target.file)
	switch {
	case err == nil:
		target.exists = true
		if links, err := LinkCount(target.file); err != nil || !info.Mode().IsRegular() || links != 1 {
			return nil, linked
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	switch kind := entry.Str("kind"); {
	case kind == "created" && !entry.Has("edit"):
	case kind == "updated":
		if target.edit, err = readInverse(entry.Object("edit")); err != nil {
			return nil, err
		}
	default:
		return nil, errInvalidInverse
	}
	target.current, err = fixwrite.CurrentText(target.file)
	return target, err
}

// isChanged is true when the file no longer holds what the run wrote.
func (target *undoTarget) isChanged() bool {
	return target.current == nil || digest(*target.current) != target.afterHash
}

// isReversed is true for a file an interrupted reversal already brought back.
func (target *undoTarget) isReversed() bool {
	if target.edit == nil {
		return !target.exists && target.current == nil
	}
	return target.current != nil && digest(*target.current) == target.edit.beforeHash
}

func (target *undoTarget) reversed() (fixwrite.Edit, error) {
	update := fixwrite.Edit{File: target.file, Before: target.current}
	if target.edit == nil {
		return update, nil
	}
	current := *target.current
	if target.edit.splitsPair(current) {
		return update, splitPairError(target.name)
	}
	start, _, startOK := byteOffset(current, target.edit.start)
	end, _, endOK := byteOffset(current, target.edit.end)
	if !startOK || !endOK {
		return update, errInvalidInverse
	}
	original := current[:start] + target.edit.original + current[end:]
	if original == current || digest(original) != target.edit.beforeHash {
		return update, errors.New("The inverse edit does not reconstruct the recorded original: " + target.name)
	}
	update.After = &original
	return update, nil
}

// unsupportedProof explains a proof whose hash does not match. The JSON reader cannot hold half a surrogate pair, so a
// recorded text with one changes the hash; that receipt is sound but cannot be undone here.
func unsupportedProof(root string, files []any) error {
	for _, item := range files {
		entry, _ := item.(*jsv.Object)
		target, err := undoTargetOf(root, entry)
		if err == nil && target.edit != nil && !target.isChanged() && target.edit.splitsPair(*target.current) {
			return splitPairError(target.name)
		}
	}
	return errUnsupportedProof
}

// UndoEdits are the edits that undo a recorded run, checked against its proof and the current files. recovering skips
// the files that an interrupted reversal already brought back. Nothing is written.
func UndoEdits(directory string, proof jsv.Value, recovering bool) ([]fixwrite.Edit, error) {
	recorded, _ := proof.(*jsv.Object)
	if recorded == nil {
		return nil, errUnsupportedProof
	}
	version, _ := recorded.Int("version")
	files, _ := recorded.Array("files")
	if version != 1 || len(files) == 0 {
		return nil, errUnsupportedProof
	}
	root, err := fixwrite.RealTarget(directory)
	if err != nil {
		return nil, err
	}
	if recorded.Str("manifestHash") != digest(jsv.MustStringify(files, 0)) {
		return nil, unsupportedProof(root, files)
	}
	visited := map[string]bool{}
	var changed []string
	var updates []fixwrite.Edit
	for _, item := range files {
		entry, _ := item.(*jsv.Object)
		target, err := undoTargetOf(root, entry)
		if err != nil {
			return nil, err
		}
		key := system.FileKey(target.file)
		if visited[key] {
			return nil, errors.New("Reversal target is duplicated or linked: " + target.name)
		}
		visited[key] = true
		if recovering && target.isReversed() {
			continue
		}
		if target.isChanged() {
			// Keep going so the refusal names every changed file, not only the first.
			changed = append(changed, target.name)
			continue
		}
		update, err := target.reversed()
		if err != nil {
			return nil, err
		}
		updates = append(updates, update)
	}
	if len(changed) > 0 {
		return nil, errors.New("Reversal target changed since the recorded fix: " + strings.Join(changed, ", "))
	}
	return updates, nil
}
