package engine

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// listedNames is how the project's file listing spells each file the request plans, keyed by the file's path in a
// program. On a disk that ignores letter case a program otherwise names a file as whichever import or root reached it
// first spelled it, so findings and their ids would differ from the ones a case-sensitive disk reports.
type listedNames map[tspath.Path]string

// listedNamesOf collects the names of every job's roots and inputs. A disk that tells letter case apart needs none.
func listedNamesOf(jobs []protocol.Job, currentDirectory string, caseSensitive bool) listedNames {
	if caseSensitive {
		return nil
	}
	names := listedNames{}
	addFiles := func(files []string) {
		for _, file := range files {
			name := tspath.NormalizeSlashes(file)
			path := tspath.ToPath(name, currentDirectory, false)
			// Two spellings planned for one file leave no single listed name, so the program keeps its own.
			if known, seen := names[path]; seen && known != name {
				name = ""
			}
			names[path] = name
		}
	}
	for _, job := range jobs {
		addFiles(job.Roots)
		// A whole-project job often has the same files in both lists.
		if !slices.Equal(job.Roots, job.Inputs) {
			addFiles(job.Inputs)
		}
	}
	return names
}
