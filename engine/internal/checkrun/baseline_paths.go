package checkrun

// What is said when --baseline or --write-baseline names a path that cannot hold a baseline.

import (
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// recreateBaseline follows the name of a baseline that cannot be used. --write-baseline keeps the sections of the
// other checkers, so it refuses a broken file too.
const recreateBaseline = ". Fix the file, or delete it and record a new one with --write-baseline."

// baselineFolder is the failure of a baseline path that is a folder; nil for any other path.
func baselineFolder(file string) error {
	if info, err := observed.Stat(file); err != nil || !info.IsDir() {
		return nil
	}
	return &baselineError{"The baseline path is a folder: " + file + ". Name a file in it, such as " + defaultBaselineFileName + "."}
}

func unreadableBaseline(file string, err error) error {
	if folder := baselineFolder(file); folder != nil {
		return folder
	}
	if problem := system.ReadProblem(err); problem != "" {
		return &baselineError{"Cannot read the baseline at " + file + ": " + problem}
	}
	return &baselineError{err.Error()}
}

func unwritableBaseline(file string, err error) error {
	if folder := baselineFolder(file); folder != nil {
		return folder
	}
	if blocking := fileAbove(file); blocking != "" {
		return &baselineError{"Cannot write the baseline to " + file + ": " + blocking + " is a file, not a folder. Choose another path."}
	}
	if reason := nodeDescriptions[system.ErrorCode(err)]; reason != "" {
		return &baselineError{"Cannot write the baseline to " + file + ": " + reason + ". Choose a path you can write to."}
	}
	return &baselineError{err.Error()}
}

// fileAbove is the file that stands where file needs a folder, or "".
func fileAbove(file string) string {
	for folder := filepath.Dir(file); folder != filepath.Dir(folder); folder = filepath.Dir(folder) {
		info, err := observed.Stat(folder)
		if err != nil {
			continue
		}
		if info.IsDir() {
			return ""
		}
		return folder
	}
	return ""
}
