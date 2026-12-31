package replay

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
)

// A check finds the files that may hold a secret with `git grep` over the tracked files (filesci.SearchTrackedText).
// Asking that again would read the whole working tree, so a stored result instead depends on everything the answer
// is made from, as gitattributes(5) and git-grep(1) define it:
//
//   - the index, which names the files and holds the content of those Git does not read from disk;
//   - every tracked file read from disk;
//   - what marks a file as binary: the .gitattributes of every tracked folder, info/attributes, the global and the
//     system attribute files, and the repository's settings.
//
// The index and the settings are asked again on every replay; the files are stamped like any other the check read.
// Git did not say which of them it found, so each is recorded as a question without an answer.

const (
	// gitProbed is a path Git looked at, and gitRead one whose content it used when it was there.
	gitProbed = observed.Entry | observed.Unanswered
	gitRead   = gitProbed | observed.Content
)

const (
	// searchRunner asks the extra questions: the planner's runner, which starts git once per question.
	searchRunner = "plan/files"
	// searchBuffer bounds the index listing, like the planner's own.
	searchBuffer = "134217728"
	// gitLinkMode is the index mode of a submodule, which is a folder on disk.
	gitLinkMode = "160000"
)

// searchOptions are the `git grep` options that search the tracked files of the working tree and nothing else.
// Any other option, or a revision before `--`, reads objects or untracked files.
var searchOptions = []string{"-I", "-l", "-z", "-E", "-F"}

// unfollowedSettings make `git grep` read what this model does not cover: attributes from a commit, or the files of
// submodules.
var unfollowedSettings = []string{"attr.tree", "submodule.recurse", "grep.recursesubmodules"}

// treeSearch reports whether a git command is a search of the tracked files of the working tree.
func treeSearch(args []string) bool {
	if len(args) == 0 || args[0] != "grep" {
		return false
	}
	for index := 1; index < len(args); index++ {
		switch argument := args[index]; {
		case argument == "--":
			return true
		case argument == "-e":
			index++
		case !slices.Contains(searchOptions, argument):
			return false
		}
	}
	return false
}

// searchInputs fills in what the answer of a search depends on: paths to stamp, and the queries a replay asks in its
// place.
func searchInputs(search observed.Query, stand *inputs) {
	stand.queries, stand.outside, stand.err = searchQueries(search, stand.paths)
}

// searchQueries asks Git what a search in the same folder reads. outside: the folder is in no repository.
func searchQueries(search observed.Query, paths map[string]observed.Kind) (queries []observed.Query, outside bool, err error) {
	runner := observed.RunnerNamed(searchRunner)
	if runner == nil {
		return nil, false, fmt.Errorf("no runner named %s", searchRunner)
	}
	asked := func(directory string, args []string, answer observed.Answer) observed.Query {
		return observed.Query{Runner: searchRunner, Directory: directory, Args: args, Options: searchBuffer,
			Answer: answer.Digest(), Status: answer.Status}
	}
	locate := []string{"rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir"}
	located := runner(search.Directory, locate, searchBuffer)
	if located.Failure != "" {
		return nil, false, fmt.Errorf("git rev-parse did not finish: %s", located.Failure)
	}
	queries = []observed.Query{asked(search.Directory, locate, located)}
	if located.Status != 0 {
		// Outside a repository the search fails, and keeps failing until the folder becomes one.
		return queries, true, nil
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(located.Stdout, "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 2 {
		return nil, false, fmt.Errorf("git rev-parse printed %d lines", len(lines))
	}
	top, common := filepath.FromSlash(lines[0]), filepath.FromSlash(lines[1])
	// Git starts slowly on some systems, so the remaining questions are asked together.
	questions := [][]string{
		{"config", "-z", "--list", "--includes", "--show-origin"},
		{"ls-files", "-s", "-v", "-z", "--cached"},
		{"var", "GIT_ATTR_SYSTEM"},
		{"var", "GIT_ATTR_GLOBAL"},
	}
	answers := make([]observed.Answer, len(questions))
	var group parallel.Group
	for index, question := range questions {
		group.Go(func() { answers[index] = runner(top, question, searchBuffer) })
	}
	group.Wait()
	for index, answer := range answers[:2] {
		if answer.Failure != "" || answer.Status != 0 {
			return nil, false, fmt.Errorf("git %s failed: status %d %s", questions[index][0], answer.Status, answer.Failure)
		}
		queries = append(queries, asked(top, questions[index], answer))
	}
	// Each setting follows the file it comes from.
	settings := strings.Split(answers[0].Stdout, "\x00")
	for index := 0; index+1 < len(settings); index += 2 {
		name, _, _ := strings.Cut(settings[index+1], "\n")
		if slices.Contains(unfollowedSettings, strings.ToLower(name)) {
			return nil, false, fmt.Errorf("the git setting %s", name)
		}
		// The search read its settings before they were asked for here; a file of them that changed in between
		// is told by its stamp, like any file the check read.
		if file, isFile := strings.CutPrefix(settings[index], "file:"); isFile {
			file = filepath.FromSlash(file)
			if !filepath.IsAbs(file) {
				file = filepath.Join(top, file)
			}
			paths[file] |= gitRead
		}
	}
	if err := trackedInputs(top, answers[1].Stdout, paths); err != nil {
		return nil, false, err
	}
	paths[filepath.Join(common, "info", "attributes")] |= gitRead
	// The locations of the global and system attribute files follow from the git build, the environment and the
	// settings, which the key, the stamp of git itself and the settings query cover; only the files are stamped.
	for index, answer := range answers[2:] {
		file := strings.TrimRight(answer.Stdout, "\r\n")
		switch {
		case answer.Failure == "" && answer.Status == 0 && filepath.IsAbs(filepath.FromSlash(file)):
			paths[filepath.FromSlash(file)] |= gitRead
		case answer.Failure == "" && answer.Status == 1 && file == "" && answer.Stderr == "":
			// Git has no such file configured.
		default:
			// An older git cannot say where the files are.
			return nil, false, fmt.Errorf("git %s is not available", strings.Join(questions[2+index], " "))
		}
	}
	return queries, false, nil
}

// trackedInputs adds every tracked file Git reads from disk, and the .gitattributes of every tracked folder, present
// or not. An entry marked skip-worktree or assume-unchanged is read from the object its index entry names.
func trackedInputs(top string, listing string, paths map[string]observed.Kind) error {
	folders := map[string]struct{}{"": {}}
	for _, line := range strings.Split(listing, "\x00") {
		if line == "" {
			continue
		}
		details, path, found := strings.Cut(line, "\t")
		fields := strings.Fields(details)
		if !found || len(fields) != 4 || len(fields[0]) != 1 {
			return fmt.Errorf("an index entry git ls-files printed could not be read")
		}
		for folder := path; ; {
			slash := strings.LastIndexByte(folder, '/')
			if slash < 0 {
				break
			}
			folder = folder[:slash]
			if _, seen := folders[folder]; seen {
				break
			}
			folders[folder] = struct{}{}
		}
		file := filepath.Join(top, filepath.FromSlash(path))
		switch tag := fields[0][0]; {
		case tag == 'S' || ('a' <= tag && tag <= 'z'):
		case fields[1] == gitLinkMode:
			paths[file] |= gitProbed
		default:
			paths[file] |= gitRead
		}
	}
	for folder := range folders {
		paths[filepath.Join(top, filepath.FromSlash(folder), ".gitattributes")] |= gitRead
	}
	return nil
}
