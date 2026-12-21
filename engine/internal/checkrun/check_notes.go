package checkrun

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
)

// missingBaseNoteBody is check.ts's missingBaseNote up to its line end, anchored where a line starts.
var missingBaseNoteBody = regexp.MustCompile(`^Note: (?:[^\r\n]+\(\d+,\d+\) )?File '([^'\r\n]+)' not found\. Checked with this config's own settings( and JSX enabled)? until it is installed\.`)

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
			base:  text[start+match[2] : start+match[3]],
			jsx:   match[4] >= 0,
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
