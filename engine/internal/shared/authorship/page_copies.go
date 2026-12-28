package authorship

import (
	"path"
	"slices"
	"strings"
)

const pageCopyReason = "A build file of this project copies this page from another one with cp. Change that page and run the build again."

// A build often copies a page into one output folder and from there into the next.
const maxCopySteps = 3

type pageCopy struct{ target, source string }

// isCopiedByBuild follows the cp commands of the build files from a page back to a file of the project. The two have to be
// the same still, since a page may have been edited by hand after some script once wrote it.
func (copies *Judge) isCopiedByBuild(file, text string) bool {
	copies.concatenations()
	target := file
	for range maxCopySteps {
		step := slices.IndexFunc(copies.duplicated, func(command pageCopy) bool { return command.target == target })
		if step < 0 {
			return false
		}
		source := copies.duplicated[step].source
		// A page that is also copied back is kept by hand, and the other one is its backup.
		if source == file || slices.Contains(copies.duplicated, pageCopy{target: source, source: file}) {
			return false
		}
		if slices.Contains(copies.filesByName()[path.Base(source)], source) {
			return withPlainLines(copies.text(source)) == withPlainLines(text)
		}
		target = source
	}
	return false
}

func withPlainLines(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

// pageCopiesIn reads the cp commands that name a page. A path can start at the root of the project or beside the build
// file, so both readings are kept, and the caller asks for a source that exists.
func pageCopiesIn(file, text string) []pageCopy {
	var found []pageCopy
	for line := range strings.Lines(text) {
		if !strings.Contains(line, "cp ") || !strings.Contains(line, ".htm") {
			continue
		}
		for _, command := range strings.FieldsFunc(line, func(character rune) bool { return strings.ContainsRune(";&|", character) }) {
			sources, destination := copyArguments(command)
			found = append(found, copiesBetween(sources, destination, path.Dir(file))...)
		}
	}
	return found
}

func copiesBetween(sources []string, destination, buildFolder string) []pageCopy {
	var found []pageCopy
	for _, source := range sources {
		target := destination
		if !isPage(target) {
			target = path.Join(target, path.Base(source))
		}
		for _, folder := range []string{buildFolder, "."} {
			found = append(found, pageCopy{target: path.Join(folder, target), source: path.Join(folder, source)})
		}
	}
	return found
}

// copyArguments returns the pages that a cp command names and where it puts them, or nothing for any other command.
func copyArguments(command string) (pages []string, destination string) {
	words := strings.Fields(command)
	if len(words) == 0 || strings.TrimLeft(words[0], "@-") != "cp" {
		return nil, ""
	}
	var paths []string
	for _, word := range words[1:] {
		if strings.HasPrefix(word, "-") {
			continue
		}
		written := startFolder.ReplaceAllString(strings.Trim(word, `"'`), "")
		// A variable, a pattern or a redirection does not tell which file is meant.
		if written == "" || path.IsAbs(written) || strings.ContainsAny(written, "$*?{}[]()<>`\\") {
			return nil, ""
		}
		paths = append(paths, written)
	}
	if len(paths) < 2 {
		return nil, ""
	}
	last := len(paths) - 1
	return slices.DeleteFunc(paths[:last:last], func(source string) bool { return !isPage(source) }), paths[last]
}
