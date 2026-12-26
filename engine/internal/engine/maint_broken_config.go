package engine

import (
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// brokenConfigs lists the broken configs a maintainability scan read as skipped input. Only the scan's owner binds
// configs, so it needs no lock.
type brokenConfigs struct {
	program *rule.Program
	root    string
	seen    map[string]bool
	skipped []model.SkippedFile
}

func (broken *brokenConfigs) record(config tsconfig.BrokenConfig) {
	if broken.seen[config.File] {
		return
	}
	if broken.seen == nil {
		broken.seen = map[string]bool{}
	}
	broken.seen[config.File] = true
	file, err := filepath.Rel(broken.root, config.File)
	if err != nil {
		file = config.File
	}
	broken.skipped = append(broken.skipped, model.SkippedFile{File: filepath.ToSlash(file), Reason: config.Reason()})
	broken.program.NoteOnce("broken-config:"+config.File, "Note: "+config.Reason())
}

// heldReports keeps what a resolver working beside the scan's owner has to tell it: the notes of its own program and
// the broken configs it read. The owner hears them later, in the order they were made.
type heldReports struct {
	program *rule.Program
	configs []heldConfig
}

// heldConfig is a broken config and how many notes the resolver had made before it.
type heldConfig struct {
	notesBefore int
	config      tsconfig.BrokenConfig
}

func (held *heldReports) record(config tsconfig.BrokenConfig) {
	held.configs = append(held.configs, heldConfig{notesBefore: held.program.NoteCount(), config: config})
}

// replay tells the owner everything held, as if the resolver had worked on the owner's goroutine.
func (held *heldReports) replay(owner *rule.Program, broken *brokenConfigs) {
	notes := held.program.TakeKeyedNotes()
	told := 0
	tellNotes := func(end int) {
		for ; told < end; told++ {
			if note := notes[told]; note.Key == "" {
				owner.Note(note.Line)
			} else {
				owner.NoteOnce(note.Key, note.Line)
			}
		}
	}
	for _, reported := range held.configs {
		tellNotes(reported.notesBefore)
		broken.record(reported.config)
	}
	held.configs = nil
	tellNotes(len(notes))
}
