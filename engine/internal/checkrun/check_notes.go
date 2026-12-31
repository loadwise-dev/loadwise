package checkrun

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes/flowskips"
)

// missingBaseNoteBody is check.ts's missingBaseNote up to its line end, anchored where a line starts.
// A generated base that cannot be read is one too, and both may name the command that generates it.
var missingBaseNoteBody = regexp.MustCompile(`^Note: (?:[^\r\n]+\(\d+,\d+\) )?(?:File '([^'\r\n]+)' not found|Cannot read file '([^'\r\n]+)')\. Checked with this config's own settings( and JSX enabled)? until it is installed\.(?: Run [^\r\n]+)?`)

// missingBaseNote is one match of missingBaseNote in a text.
type missingBaseNote struct {
	start, end int
	base       string
	jsx        bool
}

// missingBaseNotes are the matches of the global, multiline missingBaseNote in text: a line starts after \n, \r,
// U+2028 or U+2029, and the note ends with `\r?(?:\n|$)`, where $ is the end or a line terminator.
func missingBaseNotes(text string) []missingBaseNote {
	var notes []missingBaseNote
	for from := 0; ; {
		offset := strings.Index(text[from:], "Note: ")
		if offset < 0 {
			return notes
		}
		start := from + offset
		from = start + 1
		if !startsLine(text, start) {
			continue
		}
		match := missingBaseNoteBody.FindStringSubmatchIndex(text[start:])
		if match == nil {
			continue
		}
		end, ok := noteLineEnd(text, start+match[1])
		if !ok {
			continue
		}
		notes = append(notes, missingBaseNote{
			start: start,
			end:   end,
			// Only one of the two quoted names matched.
			base: text[start+max(match[2], match[4]) : start+max(match[3], match[5])],
			jsx:  match[6] >= 0,
		})
		from = end
	}
}

func startsLine(text string, at int) bool {
	return at == 0 || text[at-1] == '\n' || text[at-1] == '\r' ||
		strings.HasSuffix(text[:at], "\u2028") || strings.HasSuffix(text[:at], "\u2029")
}

func startsWithTerminator(text string) bool {
	return text == "" || text[0] == '\n' || text[0] == '\r' ||
		strings.HasPrefix(text, "\u2028") || strings.HasPrefix(text, "\u2029")
}

// noteLineEnd is where `\r?(?:\n|$)` matched at at ends, preferring to take the \r.
func noteLineEnd(text string, at int) (int, bool) {
	rest := text[at:]
	switch {
	case strings.HasPrefix(rest, "\r\n"):
		return at + 2, true
	case strings.HasPrefix(rest, "\r") && startsWithTerminator(rest[1:]):
		return at + 1, true
	case strings.HasPrefix(rest, "\n"):
		return at + 1, true
	case startsWithTerminator(rest):
		return at, true
	}
	return 0, false
}

// brokenConfigNote starts the note of a config with a syntax error, which the source scan and maintainability both
// make.
const brokenConfigNote = "Note: Invalid compiler configuration "

// dedupeBrokenConfigNotes leaves each broken config's note to the first checker that made it.
func dedupeBrokenConfigNotes(runs []*text.ChildRun) []*text.ChildRun {
	noted := map[string]bool{}
	deduped := slices.Clone(runs)
	for index, run := range runs {
		if run == nil || !strings.Contains(run.Stderr, brokenConfigNote) {
			continue
		}
		var stderr strings.Builder
		for line := range strings.Lines(run.Stderr) {
			if rest, broken := strings.CutPrefix(line, brokenConfigNote); broken && alreadyNotedConfig(rest, noted) {
				continue
			}
			stderr.WriteString(line)
		}
		copied := *run
		copied.Stderr = stderr.String()
		deduped[index] = &copied
	}
	return deduped
}

// alreadyNotedConfig reports whether the config of a broken-config note was noted before, and records it.
func alreadyNotedConfig(note string, noted map[string]bool) bool {
	// The file names the config: the two parsers may word one error differently.
	file, _, _ := strings.Cut(note, ": ")
	if noted[file] {
		return true
	}
	noted[file] = true
	return false
}

// dedupeMissingBaseNotes is dedupeMissingBaseNotes of check.ts: a missing tsconfig base that several checkers warn
// about is noted once, by the first checker, with the note that says JSX is enabled when one does.
func dedupeMissingBaseNotes(runs []*text.ChildRun) []*text.ChildRun {
	preferred := map[string]string{}
	found := make([][]missingBaseNote, len(runs))
	for index, run := range runs {
		if run == nil || run.Stderr == "" {
			continue
		}
		found[index] = missingBaseNotes(run.Stderr)
		for _, note := range found[index] {
			if _, known := preferred[note.base]; note.jsx || !known {
				preferred[note.base] = run.Stderr[note.start:note.end]
			}
		}
	}
	reported := map[string]bool{}
	deduped := make([]*text.ChildRun, len(runs))
	for index, run := range runs {
		deduped[index] = run
		if len(found[index]) == 0 {
			continue
		}
		var stderr strings.Builder
		last := 0
		for _, note := range found[index] {
			stderr.WriteString(run.Stderr[last:note.start])
			if !reported[note.base] {
				reported[note.base] = true
				stderr.WriteString(preferred[note.base])
			}
			last = note.end
		}
		stderr.WriteString(run.Stderr[last:])
		if stderr.String() != run.Stderr {
			copied := *run
			copied.Stderr = stderr.String()
			deduped[index] = &copied
		}
	}
	return deduped
}

// Independent checkers can report the same ignored compiler option, TSX fallback, unreadable file or folder, file that does
// not parse, or mistake of the user.
func dedupeCompilerNotes(runs []*text.ChildRun) []*text.ChildRun {
	reported := map[string]bool{}
	deduped := make([]*text.ChildRun, len(runs))
	for index, run := range runs {
		deduped[index] = run
		if run == nil || run.Stderr == "" {
			continue
		}
		var stderr strings.Builder
		for line := range strings.SplitAfterSeq(run.Stderr, "\n") {
			note := strings.TrimSuffix(line, "\n")
			if (tsconfig.IsIgnoredNote(note) || strings.HasPrefix(note, engine.TSXNotePrefix) || files.IsSkippedNote(note) ||
				lwconfig.IsUserMistake(note)) && alreadyReported(note, reported) || alreadyNotedUnparsed(note, reported) {
				continue
			}
			stderr.WriteString(line)
		}
		if stderr.Len() != len(run.Stderr) {
			copied := *run
			copied.Stderr = stderr.String()
			deduped[index] = &copied
		}
	}
	return deduped
}

// unparsedFileNote names a file that does not parse. The two parsers may word one failure differently.
var unparsedFileNote = regexp.MustCompile(`^Note: (.+?):\d+:\d+ .*` + regexp.QuoteMeta(flowskips.UnparsedNoteEnd) + `$`)

// alreadyNotedUnparsed reports whether the note is about a file that was already noted as one that does not parse.
func alreadyNotedUnparsed(note string, reported map[string]bool) bool {
	named := unparsedFileNote.FindStringSubmatch(note)
	return named != nil && alreadyReported("unparsed "+named[1], reported)
}

// alreadyReported reports whether the note was written before, and records it.
func alreadyReported(note string, reported map[string]bool) bool {
	if reported[note] {
		return true
	}
	reported[note] = true
	return false
}
