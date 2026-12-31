package analysismodule

import (
	"iter"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	localeBundleReason = "This file is one of many in a folder that are each named by a locale and never imported, so a host may load them by locale. Check that before removing it."
	namedTestReason    = "This test file is named for a test runner, which loads it without an import."
	runnerGlobReason   = "A test runner in a package script reads the files of a pattern that matches this one, so it may be run without an import."
)

// explainPickedUpByName gives context to unused files that something loads by their name.
func explainPickedUpByName(project scannedProject, inventory []string, unused []*rule.Finding) {
	var files []*rule.Finding
	for _, finding := range unused {
		if finding.RuleID() == "unreferenced-file" {
			files = append(files, finding)
		}
	}
	if len(files) == 0 {
		return
	}
	bundles := localeBundles(inventory, files)
	runs := runnerPatterns(project, inventory)
	for _, finding := range files {
		switch file := finding.File(); {
		case bundles[file]:
			hideUnused(finding, localeBundleReason)
		case runs(file):
			hideUnused(finding, runnerGlobReason)
		case testsFileName.MatchString(file) && testCall.MatchString(readSmallFile(project.fileSystem, project.root, file)):
			hideUnused(finding, namedTestReason)
		}
	}
}

// Meteor, Karma and others take `name.tests.js` and `name-tests.js` as tests.
var testsFileName = regexp.MustCompile(`[._-](?:app-)?(?:tests|specs|test|spec)\.[cm]?[jt]sx?$`)
var testCall = regexp.MustCompile(`(?m)^\s*(?:describe|it|test|suite|Tinytest\.\w+|QUnit\.(?:module|test))\s*\(`)

var localeName = regexp.MustCompile(`^[a-z]{2,3}(?:[_-](?:[A-Z]{2}|[A-Z][a-z]{3}|[0-9]{3}))?(?:@[a-z]+)?\.[cm]?[jt]s$`)

// minimumLocaleBundles keeps a folder with a few two-letter names, such as `db.js` and `ui.js`, from passing.
const minimumLocaleBundles = 5

// localeBundles are the unused files of folders where nearly every script named by a locale is unused.
func localeBundles(inventory []string, unused []*rule.Finding) map[string]bool {
	byFolder := map[string][]string{}
	for _, finding := range unused {
		if file := finding.File(); localeName.MatchString(nodepath.Posix.Basename(file)) {
			folder := nodepath.Posix.Dirname(file)
			byFolder[folder] = append(byFolder[folder], file)
		}
	}
	named := map[string]int{}
	for _, file := range inventory {
		if folder := nodepath.Posix.Dirname(file); byFolder[folder] != nil && localeName.MatchString(nodepath.Posix.Basename(file)) {
			named[folder]++
		}
	}
	bundles := map[string]bool{}
	for folder, files := range byFolder {
		// An application often imports its default language and loads the rest.
		if len(files)*5 >= named[folder]*4 && nameLanguages(files) {
			for _, file := range files {
				bundles[file] = true
			}
		}
	}
	return bundles
}

// nameLanguages is whether enough of the files, and nearly all of them, start with a real language code. A project may
// write a few of its own, such as `jp`.
func nameLanguages(files []string) bool {
	languages := 0
	for _, file := range files {
		if namesLanguage(file) {
			languages++
		}
	}
	return languages >= minimumLocaleBundles && languages*5 >= len(files)*4
}

// Linters, formatters and compilers also take patterns, but reading a file there is not using it.
var patternRunners = map[string]bool{"check-dts": true, "tsd": true, "ava": true, "tap": true, "tape": true, "jasmine": true, "qunit": true}

var commandSeparator = regexp.MustCompile(`&&|\|\||[;|]`)

// runnerPattern is a pattern that a package script gives a test runner, from the folder of the package. A pattern
// that takes every file counts only for a name with a kind in it, such as `list.types.ts`.
type runnerPattern struct {
	folder   string
	patterns []*system.GlobPattern
	takesAll bool
}

var takesAllEnd = regexp.MustCompile(`(?:^|/)\*(?:\.[cm]?[jt]sx?)?$`)

// runnerPatterns is whether a test runner of a package script reads the file.
func runnerPatterns(project scannedProject, inventory []string) func(file string) bool {
	var patterns []runnerPattern
	for folder, command := range packageCommands(project, inventory) {
		for _, part := range commandSeparator.Split(command, -1) {
			for _, pattern := range runnerArguments(part) {
				pattern = strings.TrimPrefix(pattern, "./")
				patterns = append(patterns, runnerPattern{folder: folder, patterns: toolGlobExpressions(pattern), takesAll: takesAllEnd.MatchString(pattern)})
			}
		}
	}
	return func(file string) bool {
		base := nodepath.Posix.Basename(file)
		hasKind := strings.Contains(strings.TrimSuffix(base, nodepath.Posix.Extname(base)), ".")
		for _, pattern := range patterns {
			relative, inside := file, true
			if pattern.folder != "." {
				relative, inside = strings.CutPrefix(file, pattern.folder+"/")
			}
			if inside && (hasKind || !pattern.takesAll) && anyGlobMatches(pattern.patterns, relative) {
				return true
			}
		}
		return false
	}
}

// runnerArguments are the patterns of a command that starts a test runner.
func runnerArguments(command string) []string {
	words := strings.Fields(command)
	for len(words) > 0 && (words[0] == "cross-env" || words[0] == "npx" || strings.Contains(words[0], "=")) {
		words = words[1:]
	}
	if len(words) == 0 || !patternRunners[words[0]] {
		return nil
	}
	var patterns []string
	for _, word := range words[1:] {
		if word = strings.Trim(word, `"'`); strings.Contains(word, "*") && !strings.HasPrefix(word, "-") && !strings.HasPrefix(word, "!") {
			patterns = append(patterns, word)
		}
	}
	return patterns
}

// packageCommands yields each script of each package with the folder of its package.
func packageCommands(project scannedProject, inventory []string) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for _, file := range inventory {
			if nodepath.Posix.Basename(file) != "package.json" {
				continue
			}
			scripts, isObject := asJSONObject(valueOf(project.readConfig(file), "scripts"))
			if !isObject {
				continue
			}
			for _, name := range objectKeys(scripts) {
				if command, _ := valueOf(scripts, name).(string); !yield(nodepath.Posix.Dirname(file), command) {
					return
				}
			}
		}
	}
}
