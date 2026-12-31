package flowskips

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	// A shebang, then comments only: where the `@flow` pragma sits.
	leadingComments = jsre.MustCompile(`^(?:#![^\n]*)?(?:\s|\/\/[^\n]*|\/\*[\s\S]*?\*\/)*`, "")
	javaScript      = jsre.MustCompile(`\.[cm]?jsx?$`, "i")
	flowPragma      = jsre.MustCompile(`@flow\b`, "")
	lineBreak       = jsre.MustCompile(`\r?\n`, "")
)

// The compiler's "... can only be used in TypeScript files" diagnostics.
var typeScriptOnlyCodes = map[int]bool{
	8002: true, 8003: true, 8004: true, 8005: true, 8006: true, 8008: true, 8009: true, 8010: true, 8011: true,
	8012: true, 8013: true, 8016: true, 8017: true, 8037: true,
}

// The rest of a line holding one statement: no second `;`, at most simple parentheses, then a comment.
const statementEnd = `(?:[^;()]|\([^()]*\))*;?\s*(?:\/\/.*)?$`

// Whole lines only Flow accepts. Matching a marker such as `{|` anywhere would also match the inside
// of a string or a regular expression, so anything less clear keeps its own diagnostic.
var flowOnlyLines = func() []*jsre.Regexp {
	starts := []string{
		`(?:declare\s+)?(?:export\s+)?opaque\s+type\s`,
		`declare\s+export\s`,
		`import\s+typeof\s`,
		// An exact object type written on one line.
		`(?:export\s+)?type\s+[\w$]+\s*=\s*\{\|[^|{}]*\|\}`,
	}
	patterns := make([]*jsre.Regexp, len(starts))
	for index, start := range starts {
		patterns[index] = jsre.MustCompile(`^\s*`+start+statementEnd, "")
	}
	return patterns
}()

// SyntaxFailure is what classification needs from a compiler diagnostic; Line is zero-based. Unlike the TypeScript's,
// both fields are always present.
type SyntaxFailure struct {
	Code int
	Line int
}

// UnparsedNote is how a file that does not parse is listed and noted.
type UnparsedNote struct {
	Skipped model.SkippedFile
	Note    string
}

// UnparsedNoteEnd ends the note of a file that does not parse.
const UnparsedNoteEnd = " Skipped that file, which does not parse."

// diagnosticPlace is where a compiler diagnostic is, after the file's name.
var diagnosticPlace = regexp.MustCompile(`^\((\d+),(\d+)\) `)

// UnparsedFileNote is unparsedFileNote: how a file that does not parse is listed and noted, for either engine. `file`
// is the path the report names. The note places the failure as the maintainability scan does, so that a check of both
// can tell that they name one file.
func UnparsedFileNote(file string, reason string) UnparsedNote {
	note := reason
	name := tspath.GetBaseFileName(tspath.NormalizeSlashes(file))
	if _, rest, named := strings.Cut(reason, name); named {
		if place := diagnosticPlace.FindStringSubmatch(rest); place != nil {
			note = file + ":" + place[1] + ":" + place[2] + " " + rest[len(place[0]):]
		}
	}
	return UnparsedNote{Skipped: model.SkippedFile{File: file, Reason: reason}, Note: note + UnparsedNoteEnd}
}

// Environment is what the classification reads from outside: files through the scan's file system, relative names
// from the working directory.
type Environment struct {
	FS               vfs.FS
	CurrentDirectory string
}

func (environment *Environment) resolve(filename string) string {
	return tspath.GetNormalizedAbsolutePath(filename, environment.CurrentDirectory)
}

// readSource is readSource: the file's text, empty when it cannot be read.
func (environment *Environment) readSource(filename string) string {
	bytes, ok := rule.ReadFileBytes(environment.FS, environment.resolve(filename))
	if !ok {
		return ""
	}
	return string(bytes)
}

func (environment *Environment) exists(path string) bool {
	return environment.FS.FileExists(path) || environment.FS.DirectoryExists(path)
}

// underFlowconfig is underFlowconfig: a `.flowconfig` in the folder or an ancestor, searching no higher than the
// repository root.
func (environment *Environment) underFlowconfig(folder string, flowconfigByFolder map[string]bool) bool {
	if known, ok := flowconfigByFolder[folder]; ok {
		return known
	}
	parent := tspath.GetDirectoryPath(folder)
	found := environment.exists(tspath.CombinePaths(folder, ".flowconfig")) ||
		(!environment.exists(tspath.CombinePaths(folder, ".git")) && parent != folder && environment.underFlowconfig(parent, flowconfigByFolder))
	flowconfigByFolder[folder] = found
	return found
}

// firstOrdinaryFailure is firstOrdinaryFailure: the index of the first diagnostic that Flow syntax does not clearly
// explain, or -1 when it explains them all. A pragma or `.flowconfig` only says the file may hold Flow types, so every
// diagnostic is checked, and without a pragma only type syntax counts.
func (environment *Environment) firstOrdinaryFailure(filename string, failures []SyntaxFailure, flowconfigByFolder map[string]bool) int {
	if !javaScript.Test(filename) {
		return 0
	}
	text := environment.readSource(filename)
	leading := ""
	if match := leadingComments.Exec(text); match != nil {
		leading = match.Groups[0]
	}
	hasPragma := flowPragma.Test(leading)
	if !hasPragma && !environment.underFlowconfig(tspath.GetDirectoryPath(environment.resolve(filename)), flowconfigByFolder) {
		return 0
	}
	var lines []string
	if hasPragma {
		lines = lineBreak.Split(text)
	}
	for index, failure := range failures {
		if typeScriptOnlyCodes[failure.Code] {
			continue
		}
		if failure.Line < 0 || failure.Line >= len(lines) {
			if hasPragma && failsOnlyOnFlowSyntax(filename, text) {
				return -1
			}
			return index
		}
		source := lines[failure.Line]
		explained := false
		for _, pattern := range flowOnlyLines {
			if pattern.Test(source) {
				explained = true
				break
			}
		}
		if !explained {
			// The line patterns explain a file without reparsing it; the rest of Flow's syntax takes a parse.
			if hasPragma && failsOnlyOnFlowSyntax(filename, text) {
				return -1
			}
			return index
		}
	}
	return -1
}

// InTestLocation is true for a test location within its own package, or within the scanned folder, such as a
// sample project under `tests/`. `reported` is the path the report names, relative to the scanned folder.
func (environment *Environment) InTestLocation(filename string, reported string) bool {
	if sharedmisc.TestPathKindInProject(environment.FS, filename, nil) != sharedmisc.TestPathNone {
		return true
	}
	if strings.HasPrefix(reported, "../") || strings.HasPrefix(reported, `..\`) {
		return false
	}
	return sharedmisc.TestPathKindOf(reported) != sharedmisc.TestPathNone
}

func flowStateOf(skippedFiles *coveragenotes.SkippedFiles) *coveragenotes.FlowState {
	if skippedFiles.Flow == nil {
		skippedFiles.Flow = &coveragenotes.FlowState{FlowconfigByFolder: map[string]bool{}}
	}
	return skippedFiles.Flow
}

// UnparsedFile is a file that does not parse.
type UnparsedFile struct {
	Filename string
	Failures []SyntaxFailure
	// Describe words the diagnostic at an index.
	Describe func(index int) UnparsedNote
}

// RecordUnparsedFile is recordUnparsedFile. A file that does not parse is listed like any skipped file, but the
// Flow-typed ones share the one note of NoteFlowSkips instead of a note each. A test or fixture file that does not
// parse is often broken on purpose, such as a fixture for a syntax-error message, so it keeps its note but is not
// listed: production coverage stays complete. A built bundle is left out like the minified files that do parse: nobody
// edits it, so a syntax its build accepted says nothing about the project's coverage. A file Loadwise refused, such as
// one nested past its limit, stays listed: the limit is Loadwise's, not the build's. A macOS metadata companion is not
// source, so nothing is said about it.
func RecordUnparsedFile(
	environment *Environment,
	sink coveragenotes.Sink,
	skippedFiles *coveragenotes.SkippedFiles,
	file UnparsedFile,
) {
	source := environment.readSource(file.Filename)
	if system.HasAppleDoubleName(file.Filename) && strings.HasPrefix(source, system.AppleDoubleMagic) {
		return
	}
	if !refused(file.Failures) && sharedmisc.IsMinifiedBundle(file.Describe(0).Skipped.File, source) {
		return
	}
	state := flowStateOf(skippedFiles)
	ordinary := environment.firstOrdinaryFailure(file.Filename, file.Failures, state.FlowconfigByFolder)
	described := file.Describe(max(ordinary, 0))
	switch {
	case ordinary != -1 && environment.InTestLocation(file.Filename, described.Skipped.File):
		coveragenotes.NoteOnce(sink, jsonKey("unparsed test file", described.Skipped.File, described.Skipped.Reason), "Note: "+described.Note)
	case ordinary != -1:
		coveragenotes.RecordSkippedFile(sink, skippedFiles, described.Skipped, described.Note)
	case !coveragenotes.IsSkippedFileRecorded(skippedFiles, described.Skipped):
		skippedFiles.Entries = append(skippedFiles.Entries, model.SkippedFile{File: described.Skipped.File, Reason: described.Skipped.Reason})
		state.Count++
	}
}

func refused(failures []SyntaxFailure) bool {
	for _, failure := range failures {
		if coresyntaxast.IsLoadwiseRefusal(failure.Code) {
			return true
		}
	}
	return false
}

// NoteFlowSkips is noteFlowSkips: the one note of the Flow-typed files skipped, once.
func NoteFlowSkips(sink coveragenotes.Sink, skippedFiles *coveragenotes.SkippedFiles) {
	state := skippedFiles.Flow
	skippedFiles.Flow = nil
	if state == nil || state.Count == 0 {
		return
	}
	files := fmt.Sprintf("%d Flow-typed files were", state.Count)
	if state.Count == 1 {
		files = "1 Flow-typed file was"
	}
	sink.Note("Note: " + files + " skipped: Flow syntax is not supported. The JSON report lists them in skippedFiles.")
}

// FlowSkipCount is flowSkipCount: Flow-typed files a worker thread skipped share the one note of the list they are
// merged into.
func FlowSkipCount(skippedFiles *coveragenotes.SkippedFiles) int {
	if skippedFiles.Flow == nil {
		return 0
	}
	return skippedFiles.Flow.Count
}

// AddFlowSkips is addFlowSkips.
func AddFlowSkips(skippedFiles *coveragenotes.SkippedFiles, count int) {
	if count == 0 {
		return
	}
	flowStateOf(skippedFiles).Count += count
}
