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
