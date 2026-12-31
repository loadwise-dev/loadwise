package fix

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

func TestLeftoversOfAnInterruptedRunAreNamed(t *testing.T) {
	const uuid = "123e4567-e89b-12d3-a456-426614174000"
	root := realFolder(t)
	edited := []fixwrite.Edit{{File: put(t, "x\n", root, "a.ts")}, {File: filepath.Join(root, "b.ts")}, {File: filepath.Join(root, "new", "c.ts")}}
	put(t, "unrelated", root, ".loadwise-notes.tmp")
	if note := leftoverTemporaryNote(edited); note != "" {
		t.Errorf("unrelated files: %q", note)
	}
	target := strings.Repeat("a", 64)
	leftovers := []string{
		put(t, "original", root, ".loadwise-"+uuid+".tmp"),
		put(t, "", root, ".loadwise-"+target+".reversal-1234-"+uuid+".lock"),
		put(t, "", root, ".loadwise-"+target+".reversal-active.lock"),
	}
	note := strings.Split(leftoverTemporaryNote(edited), "\n")
	named := note[1:]
	for index, line := range named {
		named[index] = strings.TrimPrefix(line, "  ")
	}
	slices.Sort(named)
	slices.Sort(leftovers)
	if !strings.Contains(note[0], "left in place") || !slices.Equal(named, leftovers) {
		t.Errorf("note %q", note)
	}
	for _, file := range leftovers {
		if !exists(file) {
			t.Errorf("%s was removed", file)
		}
	}
}

func TestSkippedTypeChecksAreExplainedForWrittenFilesOnly(t *testing.T) {
	r := &run{unchecked: map[string]string{"a.ts": "one", "b.ts": "one", "c.ts": "two", "d.ts": "three", "e.ts": "four", "refused.ts": "never written"}}
	written := func(files ...string) (updates []fixwrite.Edit) {
		for _, file := range files {
			updates = append(updates, fixwrite.Edit{File: file})
		}
		return updates
	}
	if note := r.typeCheckSkippedNote(written("checked.ts")); note != "" {
		t.Errorf("a checked file: %q", note)
	}
	if note := r.typeCheckSkippedNote(written("a.ts", "b.ts", "c.ts", "d.ts", "e.ts")); !strings.HasSuffix(note, ": one; two; three; and 1 more.") {
		t.Errorf("note %q", note)
	}
}

func TestClosingNotes(t *testing.T) {
	const undo, format, stage = "--record-reversal", "--no-format", "git add"
	for name, sample := range map[string]struct {
		run        command
		reversalID string
		changed    bool
		expected   []string
	}{
		"a preview without formatting": {run: command{dryRun: true}, changed: true},
		"a preview":                    {run: command{dryRun: true, format: true}, changed: true, expected: []string{format}},
		"staged fixes":                 {run: command{format: true, scope: Scope{Staged: true}}, changed: true, expected: []string{undo, stage}},
		"a run that can be undone":     {run: command{format: true}, reversalID: "abc", changed: true, expected: []string{"loadwise fix --reverse abc"}},
		"nothing changed":              {run: command{format: true, scope: Scope{Staged: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout bytes.Buffer
			session, result := &Session{Stdout: &stdout}, &outcome{Written: &Written{}, reversalID: sample.reversalID}
			sample.run.scope.Directory = t.TempDir()
			if sample.changed {
				text := "x\n"
				result.Updates = []fixwrite.Edit{{File: filepath.Join(sample.run.scope.Directory, "a.ts"), After: &text}}
			}
			session.printReport(&sample.run, result, "")
			for _, note := range []string{undo, format, stage, "loadwise fix --reverse abc"} {
				if strings.Contains(stdout.String(), note) != slices.Contains(sample.expected, note) {
					t.Errorf("%q: %q", note, stdout.String())
				}
			}
		})
	}
}
