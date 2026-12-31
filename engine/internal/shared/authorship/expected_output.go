package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const expectedReason = "A test writes this file as its expected output. Change the code under test and then update the snapshot."

var (
	// Folders such as __snapshots__, __image_snapshots__, Playwright test snapshots, and test expected-output dirs.
	snapshotFolder = regexp.MustCompile(`(?:^|/)(?:__(?:[a-z]+_)*snapshots__|[^/]+\.(?:spec|test)\.[cm]?[jt]sx?-snapshots|_expected|_*(?:tests?|specs?)_*/(?:[^/]+/)*expected)/`)
	testScriptName = regexp.MustCompile(`(?i)\.(?:spec|test)\.[cm]?[jt]sx?$`)
)

const (
	fileSnapshotCall = "toMatchFileSnapshot("
	// Fewer fixed characters in the file name, such as those of "fixtures/${name}.html", also match pages that people write.
	minFixedName = 4
)

// isExpectedOutput tells whether a test writes file and compares it with its next run.
func (copies *Judge) isExpectedOutput(file string) bool {
	if snapshotFolder.MatchString(file) && !testScriptName.MatchString(file) {
		return true
	}
	return isPage(file) && copies.matchesFileSnapshot(file)
}

// matchesFileSnapshot looks for a test beside the page or above it that writes a file of this name.
func (copies *Judge) matchesFileSnapshot(file string) bool {
	for folder := path.Dir(file); ; folder = path.Dir(folder) {
		relative := file
		if folder != "." {
			relative = strings.TrimPrefix(file, folder+"/")
		}
		if slices.ContainsFunc(copies.snapshotNames(folder), func(name *regexp.Regexp) bool { return name.MatchString(relative) }) {
			return true
		}
		if folder == "." || folder == "/" {
			return false
		}
	}
}

// snapshotNames returns what the tests directly in folder name their file snapshots, relative to that folder.
func (copies *Judge) snapshotNames(folder string) []*regexp.Regexp {
	names, known := copies.snapshots[folder]
	if known {
		return names
	}
	for _, name := range copies.filesIn(folder) {
		if testScriptName.MatchString(name) {
			names = append(names, fileSnapshotNames(copies.text(path.Join(folder, name)))...)
		}
	}
	copies.snapshots[folder] = names
	return names
}

func fileSnapshotNames(test string) []*regexp.Regexp {
	names := []*regexp.Regexp{}
	for rest := test; ; {
		_, argument, found := strings.Cut(rest, fileSnapshotCall)
		if !found {
			return names
		}
		if name := snapshotName(strings.TrimLeft(argument, " \t\r\n")); name != nil {
			names = append(names, name)
		}
		rest = argument
	}
}

// snapshotName turns a quoted or template argument into a pattern, or nil when its fixed part names too little. A
// substitution stands for any text.
func snapshotName(argument string) *regexp.Regexp {
	if argument == "" || !strings.ContainsRune("'\"`", rune(argument[0])) {
		return nil
	}
	quote := argument[0]
	fixed := []string{""}
	for index := 1; index < len(argument) && argument[index] != '\n'; index++ {
		switch {
		case argument[index] == quote:
			return fixedPattern(fixed)
		case quote == '`' && strings.HasPrefix(argument[index:], "${"):
			index += substitutionLength(argument[index:]) - 1
			fixed = append(fixed, "")
		default:
			fixed[len(fixed)-1] += string(argument[index : index+1])
		}
	}
	return nil
}

// substitutionLength is the length of the "${...}" that text starts with.
func substitutionLength(text string) int {
	depth := 0
	for index := 1; index < len(text); index++ {
		switch text[index] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return index + 1
			}
		}
	}
	return len(text)
}

func fixedPattern(fixed []string) *regexp.Regexp {
	fixed[0] = strings.TrimPrefix(fixed[0], "./")
	whole := strings.Join(fixed, "")
	fileName := path.Base(whole)
	fileName = strings.TrimSuffix(fileName, path.Ext(fileName))
	if len(fixed) > 1 && (len(fileName) < minFixedName || fileName == "index") {
		return nil
	}
	for index := range fixed {
		fixed[index] = regexp.QuoteMeta(fixed[index])
	}
	return regexp.MustCompile("^" + strings.Join(fixed, ".*") + "$")
}
