package system

import (
	"path"
	"strings"
)

// unopenedDirectoryWarning starts the line Git prints for a folder it could not read while it looked for untracked
// files. Git then leaves out what is untracked below the folder and still succeeds.
const unopenedDirectoryWarning = "warning: could not open directory '"

// UnopenedByGit stands in the reason for a folder Git left out where Loadwise itself has no error to name.
const UnopenedByGit = "not opened by Git"

// mayWarnOfDirectories says whether git prints unopenedDirectoryWarning for args, which is translated unless asked for
// in English.
func mayWarnOfDirectories(args []string) bool {
	return len(args) > 0 && args[0] == "ls-files"
}

// UnopenedDirectories are the folders at or below directory that a successful listing of it warned about, relative to
// directory. Git names them from the top of the repository; showPrefix answers `rev-parse --show-prefix` for directory
// and is only asked when there is a warning. A warning whose folder cannot be told, such as one Git cut short or whose
// name holds a line break, stands for directory itself, ".", so that it is never lost.
func UnopenedDirectories(stderr string, showPrefix func() string) []string {
	if !strings.Contains(stderr, unopenedDirectoryWarning) {
		return nil
	}
	prefix := trimLineEnding(showPrefix())
	unopened := []string{}
	for line := range strings.Lines(stderr) {
		quoted, warned := strings.CutPrefix(line, unopenedDirectoryWarning)
		if !warned {
			continue
		}
		unopened = append(unopened, unopenedDirectory(quoted, prefix))
	}
	return unopened
}

// unopenedDirectory is the folder below prefix that quoted, the rest of a warning, names.
func unopenedDirectory(quoted, prefix string) string {
	end := strings.LastIndex(quoted, "': ")
	if end < 0 {
		return "."
	}
	relative, below := strings.CutPrefix(strings.TrimSuffix(quoted[:end], "/")+"/", prefix)
	if !below {
		return "."
	}
	return path.Clean(relative)
}
