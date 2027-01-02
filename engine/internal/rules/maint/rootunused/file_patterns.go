package rootunused

import (
	"slices"
	"strconv"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// patternUse is a text that names files by a pattern, as the settings of an ORM do for its entities.
type patternUse struct {
	file string
	model.FilePattern
	// path is the pattern as matchesPath takes it.
	path string
	// extension is the TypeScript extension that the files must have. A pattern for JavaScript can mean compiled files.
	extension string
}

// wholeSourceFolder is a pattern such as `src/**/*.ts`. It says what a tool looks through, and not what is loaded.
var wholeSourceFolder = regexp.MustCompile(`^(?:\./)?[^/]+/\*\*/\*(?:\.[cm]?[jt]sx?|\.?\{[^}]*\})$`)

// compiledFolder starts a pattern for the copies that a build makes of the sources.
var compiledFolder = regexp.MustCompile(`^(?:dist|build|built|out|output|lib)/`)

var typeScriptExtension = regexp.MustCompile(`\.[cm]?tsx?$`)

var patternChoice = regexp.MustCompile(`\{[^}]*\}|\*+/?`)

func patternUses(importers []string, usages []model.ModuleUsage, isToolingFile func(string) bool) []patternUse {
	var uses []patternUse
	for position, file := range importers {
		// The patterns of tools say which files they check, not which they load.
		if len(usages[position].FilePatterns) == 0 || isToolingFile(file) {
			continue
		}
		for _, pattern := range usages[position].FilePatterns {
			if wholeSourceFolder.MatchString(pattern.Pattern) {
				continue
			}
			use := patternUse{file: file, FilePattern: pattern, extension: typeScriptExtension.FindString(pattern.Pattern)}
			path := sourceExtension.ReplaceAllString(strings.TrimLeft(pattern.Pattern, "./"), "")
			path = compiledFolder.ReplaceAllString(path, "")
			use.path = "*/" + patternChoice.ReplaceAllString(path, "*")
			uses = append(uses, use)
		}
	}
	return uses
}

func reasonOfPattern(file, runtimeName string, uses []patternUse, packages func() PackageReach) (string, bool) {
	if len(uses) == 0 {
		return "", false
	}
	// File globs match the index filename even when a module import can omit it.
	filename := "./" + runtimeName
	position := slices.IndexFunc(uses, func(use patternUse) bool {
		return strings.HasSuffix(file, use.extension) && matchesPath(filename, use.path) &&
			(packages == nil || packages().PackageOf(file) == packages().PackageOf(use.file))
	})
	if position < 0 {
		return "", false
	}
	use := uses[position]
	return "The pattern `" + use.Pattern + "` in " + use.file + ":" + strconv.Itoa(use.Line) + " matches this file, so a library may load it by its path. Check that before removing it.", true
}
