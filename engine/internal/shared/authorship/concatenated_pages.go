package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const concatenatedReason = "A build file of this project writes this page with cat from other pages. Change the source page and run the build again."

const (
	// Shorter lines, such as closing tags, are in every page.
	minSharedLineLength = 20
	minSharedLines      = 5
	// A build script sits near the root of the project. Large projects ship hundreds of others further down.
	maxBuildFolders = 2
)

var (
	// The sources and the file that the output of one cat command goes to.
	catRedirect = regexp.MustCompile(`\bcat[ \t]+((?:(?:\$\{\{[^}\n]*\}\}|[^\s|<>;&])+[ \t]+)+)>>?[ \t]*["']?((?:\$\{\{[^}\n]*\}\}|[^\s;&|"'<>])+\.html?)\b`)
	// Variables that stand for the folder the command starts from.
	startFolder = regexp.MustCompile(`^(?:\$\{\{\s*github\.workspace\s*\}\}|\$\(CURDIR\)|\$\{?PWD\}?|\$\{?GITHUB_WORKSPACE\}?)/`)
	// A command that is switched off, in a recipe, a shell script or a workflow.
	commentedLine = regexp.MustCompile(`(?m)^[ \t]*[@-]?[ \t]*#.*$`)
)

type concatenation struct{ target, source string }

// isConcatenatedPage wants the command and, since a page may have been edited by hand after some build once wrote it,
// most of the lines of a source page in the target.
func (copies *Judge) isConcatenatedPage(file, text string) bool {
	written := copies.concatenations()
	return slices.ContainsFunc(written, func(command concatenation) bool {
		// Two pages that are each written from the other are a page and its backup, and one of them is kept by hand.
		return command.target == file && !slices.Contains(written, concatenation{command.source, file}) && repeatsLines(copies.text(command.source), text)
	})
}

// concatenations reads the build files once for the whole project.
func (copies *Judge) concatenations() []concatenation {
	if copies.concatenated != nil {
		return copies.concatenated
	}
	copies.concatenated = []concatenation{}
	for _, file := range copies.inventory() {
		if isBuildFile(file) {
			commands := copies.buildCommands(file)
			copies.concatenated = append(copies.concatenated, copies.concatenationsIn(file, commands)...)
			copies.duplicated = append(copies.duplicated, pageCopiesIn(file, commands)...)
		}
	}
	return copies.concatenated
}

func isBuildFile(file string) bool {
	if isWorkflow(file) {
		return true
	}
	if strings.Count(file, "/") > maxBuildFolders {
		return false
	}
	switch path.Base(file) {
	case "Makefile", "makefile", "package.json":
		return true
	}
	return path.Ext(file) == ".sh" || path.Ext(file) == ".mk"
}

// isWorkflow leaves out every other YAML file: a project can hold thousands, and they run no commands.
func isWorkflow(file string) bool {
	return path.Dir(file) == ".github/workflows" || path.Base(file) == ".gitlab-ci.yml"
}

// buildCommands returns the text of a build file without the commands that are switched off, or "" for one too large to read.
func (copies *Judge) buildCommands(file string) string {
	text := copies.commandsIn(file)
	if path.Base(file) != "package.json" {
		text = commentedLine.ReplaceAllString(copies.text(file), "")
	}
	if len(text) > maxProducerBytes {
		return ""
	}
	return text
}

func (copies *Judge) concatenationsIn(file, text string) []concatenation {
	if !strings.Contains(text, "cat ") {
		return nil
	}
	var found []concatenation
	for _, command := range catRedirect.FindAllStringSubmatch(text, -1) {
		target := startFolder.ReplaceAllString(command[2], "")
		if path.IsAbs(target) {
			continue
		}
		for _, token := range strings.Fields(startFolder.ReplaceAllString(command[1], "")) {
			source := startFolder.ReplaceAllString(strings.Trim(token, `"'`), "")
			if folder, ok := copies.folderHolding(source, path.Dir(file)); ok && path.Join(folder, source) != path.Join(folder, target) {
				found = append(found, concatenation{path.Join(folder, target), path.Join(folder, source)})
			}
		}
	}
	return found
}

// folderHolding is the folder a command that names the page starts from. A workflow starts at the root of the project,
// other build files usually in their own folder.
func (copies *Judge) folderHolding(page, buildFolder string) (string, bool) {
	if !isPage(page) || path.IsAbs(page) {
		return "", false
	}
	for _, folder := range []string{buildFolder, "."} {
		file := path.Join(folder, page)
		if slices.Contains(copies.filesByName()[path.Base(file)], file) {
			return folder, true
		}
	}
	return "", false
}

func repeatsLines(source, target string) bool {
	shared, total := 0, 0
	for line := range strings.Lines(source) {
		if line = strings.TrimSpace(line); len(line) < minSharedLineLength {
			continue
		}
		total++
		if strings.Contains(target, line) {
			shared++
		}
	}
	return shared >= minSharedLines && shared*2 >= total
}
