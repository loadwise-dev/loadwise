package engine

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// ReplayFixtureLine lets the replay test of the recorded cases, which lives in engine_test so that it can build fixes,
// run one case.
var ReplayFixtureLine = replayFixtureLine

// ReplayedProject is where a recorded case's files live in a replay, for the fixes built on the replayed findings.
type ReplayedProject struct {
	Files map[string]string
	Cwd   string
	// Absolute is where the file a finding names lives; Restore turns the replay's paths back into the recorded ones.
	Absolute func(name string) string
	Restore  func(text string) string
}

// ReplayedProjectOf reads the files and paths of a recorded case's line.
func ReplayedProjectOf(line []byte) (*ReplayedProject, error) {
	var parsed fixtureLine
	if err := json.Unmarshal(line, &parsed); err != nil {
		return nil, err
	}
	layout := newFixtureLayout(&parsed.Golden)
	files, err := fixtureFiles(&parsed.Golden, layout, nil)
	if err != nil {
		return nil, err
	}
	return &ReplayedProject{Files: files, Cwd: layout.cwd, Absolute: layout.absolute, Restore: layout.restore}, nil
}

// NewReplayFS is an in-memory scan file system, which some fix builders ask for the scan it belongs to.
func NewReplayFS(currentDirectory string, files map[string]string) (vfs.FS, error) {
	fileSystem := newFixtureFS(files)
	_, err := fixtureScan(&fixtureLayout{cwd: currentDirectory}, fileSystem, fixtureConfig{}, nil)
	return fileSystem, err
}
