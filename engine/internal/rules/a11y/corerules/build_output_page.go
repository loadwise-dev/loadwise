package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const (
	maxMakefileDepth = 4
	assembledReason  = "A Makefile recipe in this project assembles this page from other files. Change the files it reads."
)

var changesFolder = regexp.MustCompile(`(?:^|[^\w-])(?:cd|pushd)(?:\s|$)`)
var printsFile = regexp.MustCompile(`(?:^|[^\w-])cat\s+[^\s<>|&;-]`)

// assembledByMakefile: a recipe starts the page over with `>` and adds other files to it with `>>`, so an edit made to the
// page is lost the next time the recipe runs. Appending alone would also describe a page somebody wrote and a build stamps.
func assembledByMakefile(context *RuleContext) bool {
	root := projectRoot(context)
	file := tspath.NormalizePath(context.Document.File)
	directory := tspath.GetDirectoryPath(file)
	for range maxMakefileDepth {
		if root == "" || (directory != root && !strings.HasPrefix(directory, root+"/")) {
			return false
		}
		if writtenByRecipe(context, directory, strings.TrimPrefix(file, directory+"/")) {
			return true
		}
		directory = tspath.GetDirectoryPath(directory)
	}
	return false
}

func writtenByRecipe(context *RuleContext, directory, target string) bool {
	makefile := tspath.CombinePaths(directory, "Makefile")
	if !context.FileSystem.FileExists(makefile) {
		return false
	}
	source, err := system.ReadBoundedSource(context.FileSystem, makefile, "Makefile")
	if err != nil || !strings.Contains(source, target) {
		return false
	}
	return slices.ContainsFunc(recipes(source), func(recipe []string) bool { return assembles(recipe, target) })
}

// recipes returns the tab-indented lines below each target.
func recipes(makefile string) [][]string {
	var found [][]string
	var current []string
	for line := range strings.Lines(makefile) {
		if command, indented := strings.CutPrefix(line, "\t"); indented {
			current = append(current, strings.TrimSpace(command))
		} else if strings.TrimSpace(line) != "" {
			found, current = append(found, current), nil
		}
	}
	return append(found, current)
}

// assembles is false for a recipe that reads the page before it starts it over, which makes the page its own source, for
// one that changes folder, whose paths name other files, and for one that writes a first draft without reading any file.
func assembles(recipe []string, target string) bool {
	redirect := `^[^#]*[^>#]%s[ \t]*(?:\./)?` + regexp.QuoteMeta(target) + `(?:[ \t;]|$)`
	starts := regexp.MustCompile(strings.Replace(redirect, "%s", ">", 1))
	appends := regexp.MustCompile(strings.Replace(redirect, "%s", ">>", 1))
	started, readsFile := false, false
	for _, command := range recipe {
		switch {
		case changesFolder.MatchString(command):
			return false
		case strings.HasPrefix(command, "#") || !strings.Contains(command, target):
			continue
		case !started && (!starts.MatchString(command) || strings.Count(command, target) > 1):
			return false
		case started && appends.MatchString(command) && printsFile.MatchString(command):
			readsFile = true
		}
		started = true
	}
	return readsFile
}
