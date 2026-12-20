// Port of lib/shared/reporting/coverage-notes.ts.
//
// The TypeScript prints through console.error and keeps the keys it has printed in a module-level set. The engine has
// no terminal: a note goes to the Sink of the program or scan that made it, keyed notes keep their key, and Node prints
// each key once across every job and scan (go-engine.ts), which is what the set does there.
package coveragenotes

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// Sink receives the notes of a scan. *rule.Program is one.
type Sink interface {
	// Note prints a line on stderr.
	Note(line string)
	// NoteOnce prints the line once per key across the whole run.
	NoteOnce(key string, line string)
}

var absentPathCodes = []string{"ENOENT", "ENOTDIR"}

// UnreadableNote is UnreadableNote of the TypeScript. Code is the `code` of the error, as rule.FailureCode names it,
// or its `name` when it has no code; empty for an error with neither.
type UnreadableNote struct {
	Code        string
	Location    string
	Consequence string
	AbsentCodes []string
}

// NoteUnreadable is noteUnreadable. A path that is simply absent is expected; one that exists but cannot be read loses
// coverage, said once per cause.
func NoteUnreadable(sink Sink, unreadable UnreadableNote) {
	code := unreadable.Code
	if code != "" && (contains(absentPathCodes, code) || contains(unreadable.AbsentCodes, code)) {
		return
	}
	// JSON.stringify([consequence, cause]) with an undefined cause is [consequence, null], and the template prints it
	// as "undefined".
	var key string
	cause := code
	if code == "" {
		key = jskit.JSONStringify([]any{unreadable.Consequence, nil})
		cause = "undefined"
	} else {
		key = jskit.JSONStringify([]string{unreadable.Consequence, code})
	}
	NoteOnce(sink, key, "Note: could not read "+unreadable.Location+" ("+cause+"); "+unreadable.Consequence+".")
}

func contains(codes []string, code string) bool {
	for _, known := range codes {
		if known == code {
			return true
		}
	}
	return false
}

// NoteOnce is noteOnce.
func NoteOnce(sink Sink, key string, message string) {
	sink.NoteOnce(key, message)
}

// FlowState is what flow-skips.ts keeps per skipped-file list: how many Flow-typed files were skipped and which
// folders have a .flowconfig above them. Package flowskips owns it.
type FlowState struct {
	Count              int
	FlowconfigByFolder map[string]bool
}

// SkippedFiles is a skippedFiles array of the TypeScript together with what the module keeps beside it in WeakMaps:
// the file and reason pairs it holds (a lookup instead of a scan of the list) and the Flow state of flow-skips.ts.
type SkippedFiles struct {
	Entries []model.SkippedFile
	// Flow is nil until the first Flow-typed file or hand-over of a count.
	Flow *FlowState

	keys map[string]struct{}
	size int
	last model.SkippedFile
}

func skippedKey(skipped model.SkippedFile) string {
	return jskit.JSONStringify([]string{skipped.File, skipped.Reason})
}

// skippedKeys catches the index up with entries appended since it last looked and rebuilds it when the list no longer
// starts with the entries it saw: other code appends to and splices the same list.
func (skippedFiles *SkippedFiles) skippedKeys() map[string]struct{} {
	if skippedFiles.keys == nil || skippedFiles.size > len(skippedFiles.Entries) ||
		(skippedFiles.size > 0 && skippedFiles.Entries[skippedFiles.size-1] != skippedFiles.last) {
		skippedFiles.keys = map[string]struct{}{}
		skippedFiles.size = 0
	}
	for _, skipped := range skippedFiles.Entries[skippedFiles.size:] {
		skippedFiles.keys[skippedKey(skipped)] = struct{}{}
	}
	skippedFiles.size = len(skippedFiles.Entries)
	if skippedFiles.size > 0 {
		skippedFiles.last = skippedFiles.Entries[skippedFiles.size-1]
	}
	return skippedFiles.keys
}

// IsSkippedFileRecorded is isSkippedFileRecorded.
func IsSkippedFileRecorded(skippedFiles *SkippedFiles, skipped model.SkippedFile) bool {
	_, recorded := skippedFiles.skippedKeys()[skippedKey(skipped)]
	return recorded
}

// RecordSkippedFile is recordSkippedFile: a skipped file is coverage the report lacks, so it is listed once and the
// run can never look like a pass.
func RecordSkippedFile(sink Sink, skippedFiles *SkippedFiles, skipped model.SkippedFile, note string) {
	if IsSkippedFileRecorded(skippedFiles, skipped) {
		return
	}
	skippedFiles.Entries = append(skippedFiles.Entries, model.SkippedFile{File: skipped.File, Reason: skipped.Reason})
	sink.Note("Note: " + note)
}
