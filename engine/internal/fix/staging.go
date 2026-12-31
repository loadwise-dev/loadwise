package fix

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

const combinedConflict = "%s: the combined fixes have a binding conflict (%s), so the file was not changed"

var (
	javaScriptFile = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	messageLine    = regexp.MustCompile(` at line \d+$`)
	startedRuns    atomic.Int64
)

// diagnosisKey names a text by its digest: a run asks about the same texts in every trial.
type diagnosisKey struct {
	file string
	text [sha256.Size]byte
}

type diagnosis struct {
	syntaxops.Diagnosis
	err error
}

// diagnoser remembers what the texts it was asked about parse as.
type diagnoser map[diagnosisKey]diagnosis

// run is the state of one fix run. Nothing it reads from disk is read twice: the writes compare every file with the
// text the run started from, so an edit made meanwhile stops them.
type run struct {
	directory string
	// root is the real path of directory.
	root   string
	access *fixwrite.ProjectAccess
	// types names the run to the type check, which keeps the programs it loaded for the run's earlier trials.
	types   string
	real    map[string]string
	disk    map[string]*string
	imports map[string]importBlock
	diagnoser
	// texts holds the files as the passes so far leave them, and originals what they were on disk.
	texts     *jskit.Map[string, string]
	originals *jskit.Map[string, *string]
	// unchecked says by file why the type check could not fully run for it.
	unchecked map[string]string
}

func newRun(directory string) (*run, error) {
	root, err := fixwrite.RealTarget(directory)
	if err != nil {
		return nil, err
	}
	access, err := fixwrite.NewProjectAccess([]string{directory}, directory)
	if err != nil {
		return nil, err
	}
	return &run{directory: directory, root: root, access: access,
		types: newTypeRun(),
		real:  map[string]string{}, disk: map[string]*string{}, imports: map[string]importBlock{},
		diagnoser: diagnoser{}, texts: jskit.NewMap[string, string](),
		originals: jskit.NewMap[string, *string](), unchecked: map[string]string{}}, nil
}

// target is the real path of a file a fix names.
func (r *run) target(file string) (string, error) {
	if real, known := r.real[file]; known {
		return real, nil
	}
	real, err := fixwrite.RealTarget(fixwrite.Resolve(r.directory, file))
	if err == nil {
		r.real[file] = real
	}
	return real, err
}

func (r *run) targetKey(file string) (string, error) {
	real, err := r.target(file)
	return system.FileKey(real), err
}

// text is a file as the passes so far leave it, or nil when it does not exist.
func (r *run) text(file string) (*string, error) {
	if text, staged := r.texts.Get(file); staged {
		return &text, nil
	}
	if text, known := r.disk[file]; known {
		return text, nil
	}
	text, err := fixwrite.CurrentText(file)
	if err == nil {
		r.disk[file] = text
	}
	return text, err
}

type sourceText struct {
	file string
	text *string
}

func keyOf(file, text string) diagnosisKey { return diagnosisKey{file, sha256.Sum256([]byte(text))} }

// diagnose parses the texts at once. Files that are not JavaScript or TypeScript have no diagnostics.
func (known diagnoser) diagnose(sources []sourceText) {
	pending := jskit.NewMap[diagnosisKey, sourceText]()
	for _, source := range sources {
		if source.text == nil || !javaScriptFile.MatchString(source.file) {
			continue
		}
		key := keyOf(source.file, *source.text)
		if _, asked := known[key]; !asked {
			pending.Set(key, source)
		}
	}
	keys, texts := pending.Keys(), pending.Values()
	found := make([]diagnosis, len(texts))
	parallel.For(len(texts), runtime.GOMAXPROCS(0), func(index int) {
		found[index].Diagnosis, found[index].err = syntaxops.Diagnose(texts[index].file, *texts[index].text)
	})
	for index, key := range keys {
		known[key] = found[index]
	}
}

func (known diagnoser) diagnosisOf(file string, text *string) (syntaxops.Diagnosis, error) {
	if text == nil || !javaScriptFile.MatchString(file) {
		return syntaxops.Diagnosis{}, nil
	}
	known.diagnose([]sourceText{{file, text}})
	found := known[keyOf(file, *text)]
	return found.Diagnosis, found.err
}

// firstNewMessage compares by message and count, since line numbers move with every edit.
func firstNewMessage(before, after []string) string {
	remaining := map[string]int{}
	for _, message := range before {
		remaining[messageLine.ReplaceAllString(message, "")]++
	}
	for _, message := range after {
		key := messageLine.ReplaceAllString(message, "")
		if remaining[key] == 0 {
			return message
		}
		remaining[key]--
	}
	return ""
}

// introducedSyntaxError is the first syntax error after has beyond those of before, or "".
func (known diagnoser) introducedSyntaxError(file string, before, after *string) (string, error) {
	known.diagnose([]sourceText{{file, before}, {file, after}})
	old, err := known.diagnosisOf(file, before)
	if err != nil {
		return "", err
	}
	current, err := known.diagnosisOf(file, after)
	return firstNewMessage(old.Syntax, current.Syntax), err
}

// refusal is why a fix run cannot keep the new text of a file: a syntax error or a binding conflict that its text did not
// have before. conflictFormat words the second reason from the file and the conflict.
func (known diagnoser) refusal(update fixwrite.Edit, conflictFormat string) (string, error) {
	syntaxError, err := known.introducedSyntaxError(update.File, update.Before, update.After)
	if err != nil {
		return "", err
	}
	if syntaxError != "" {
		return fmt.Sprintf("%s: the fix would introduce a syntax error (%s), so the file was not changed", update.File, syntaxError), nil
	}
	old, err := known.diagnosisOf(update.File, update.Before)
	if err != nil {
		return "", err
	}
	current, err := known.diagnosisOf(update.File, update.After)
	if err != nil {
		return "", err
	}
	if conflict := firstNewMessage(old.Binding, current.Binding); conflict != "" {
		return fmt.Sprintf(conflictFormat, update.File, conflict), nil
	}
	return "", nil
}

// staged is what a set of fixes makes of the files, before anything is written.
type staged struct {
	updates []fixwrite.Edit
	// refusals says by file why its fixes cannot be kept.
	refusals *jskit.Map[string, string]
	hunks    map[string][]edit.AppliedHunk
	// overlapFile is set when merged imports collide with another change of that file.
	overlapFile string
}

func (r *run) requireFixableOnce(file string, checked map[string]bool) error {
	if checked[file] {
		return nil
	}
	if err := r.access.RequireFixable(file); err != nil {
		return err
	}
	checked[file] = true
	return nil
}

// collectChanges are the distinct changes of the fixes, each with the real path of its file.
func (r *run) collectChanges(candidates []*Candidate) ([]edit.Change, error) {
	var changes []edit.Change
	seen, checked := map[string]bool{}, map[string]bool{}
	for _, candidate := range candidates {
		for _, change := range candidate.Changes {
			file, err := r.target(change.File)
			if err != nil {
				return nil, err
			}
			if !system.IsPathInside(r.root, file) {
				return nil, fmt.Errorf("Fix #%s targets a file outside the current project: %s", candidate.ID(), change.File)
			}
			// The path as the fix names it is checked before its target is read, also in a preview.
			if err := r.requireFixableOnce(change.File, checked); err != nil {
				return nil, err
			}
			matching := matchingChange(change)
			key := changeKey(file, matching)
			if seen[key] {
				continue
			}
			seen[key] = true
			matching.File = file
			changes = append(changes, matching)
		}
	}
	return changes, nil
}

func (r *run) matchingText(file string) (*string, error) {
	text, err := r.text(file)
	if err != nil || text == nil {
		return nil, err
	}
	unmarked := withoutByteOrderMark(*text)
	return &unmarked, nil
}

// stage applies the fixes to the current texts and checks what they make of each file.
func (r *run) stage(candidates []*Candidate) (*staged, error) {
	result := &staged{refusals: jskit.NewMap[string, string](), hunks: map[string][]edit.AppliedHunk{}}
	collected, err := r.collectChanges(candidates)
	if err != nil {
		return nil, err
	}
	changes, err := r.mergedImports(collected, func(file string, imports []edit.Change) (string, error) {
		text, err := r.matchingText(file)
		if err != nil || text == nil {
			return "", err
		}
		// Merging rebuilds the changes from the current text, so their original imports are looked for before it.
		lines := jskit.SplitLines(*text)
		if slices.ContainsFunc(imports, func(change edit.Change) bool {
			return change.Before != "" && edit.LocateChange(lines, change, true) < 0
		}) {
			result.refusals.Set(file, file+": the imports changed since the scan")
		}
		return *text, nil
	})
	if err != nil {
		return nil, err
	}
	if result.refusals.Len() > 0 || len(changes) == 0 {
		return result, nil
	}
	var written []fixwrite.Edit
	_, refused := edit.ApplyFix(changes, edit.Files{Read: r.matchingText, Write: func(file, text string) error {
		before, err := r.text(file)
		if err != nil {
			return err
		}
		if before != nil && strings.HasPrefix(*before, fixwrite.ByteOrderMark) {
			text = fixwrite.ByteOrderMark + text
		}
		written = append(written, fixwrite.Edit{File: file, Before: before, After: &text})
		return nil
	}}, edit.Options{ExactLocation: true, Capture: func(change edit.Change) {
		hunk := edit.AppliedHunk{Key: changeKey(change.File, change), Row: change.Line - 1, Added: lineCount(change.After)}
		if !change.Create {
			hunk.Removed = lineCount(change.Before)
		}
		result.hunks[change.File] = append(result.hunks[change.File], hunk)
	}})
	if err := r.keepSoundUpdates(written, result); err != nil {
		return nil, err
	}
	var reason *edit.Refused
	switch {
	case !errors.As(refused, &reason):
		return result, refused
	case reason.OverlapFile != "":
		result.refusals.Set(reason.OverlapFile, reason.Reason)
		result.overlapFile = reason.OverlapFile
		return result, nil
	}
	return nil, errors.New(reason.Reason + ". No fixes applied. Run loadwise check to choose individual fixes.")
}

func (r *run) keepSoundUpdates(written []fixwrite.Edit, result *staged) error {
	sources := make([]sourceText, 0, 2*len(written))
	for _, update := range written {
		sources = append(sources, sourceText{update.File, update.Before}, sourceText{update.File, update.After})
	}
	r.diagnose(sources)
	for _, update := range written {
		refusal, err := r.refusal(update, combinedConflict)
		if err != nil {
			return err
		}
		if refusal != "" {
			result.refusals.Set(update.File, refusal)
		} else {
			result.updates = append(result.updates, update)
		}
	}
	return nil
}

// newTypeRun names a run whose type checks share what they load.
func newTypeRun() string { return fmt.Sprintf("fix-run-%d-%d", os.Getpid(), startedRuns.Add(1)) }
