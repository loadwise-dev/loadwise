package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const duplicateRule = "duplicate-implementation"

const (
	soleSourceReason = "All but one of these functions sit in a library copy or build output, so there is no second implementation to maintain here."
	exampleReason    = "An example repeats what it needs, so that it can be read and run on its own."
	separateReason   = "These copies belong to projects that install separately and do not depend on each other, so neither can import a shared function."
	deliberateReason = "A comment beside this code says that it is copied on purpose."
	typesReason      = "Each copy works on types of its own, so one shared function cannot replace them."
)

// site is one place of a duplicate group. line is 0 when it is not known.
type site struct {
	file string
	line int
}

// duplicateReason returns why a group of equal functions is context, or "". A group is a problem of this project only
// when at least two of the places are its own code and could call one shared function.
func (copies *Judge) duplicateReason(sites []site) string {
	if len(sites) < 2 {
		return ""
	}
	twins := copies.vendoredTwins(sites)
	authored := slices.DeleteFunc(slices.Clone(sites), func(place site) bool {
		return copies.Reason(place.file) != "" || twins[place.file] ||
			copies.inGeneratedRegion(place.file, place.line) || copies.inVendoredCopy(place, sites)
	})
	shared := slices.DeleteFunc(slices.Clone(authored), func(place site) bool { return isExample(place.file) })
	switch {
	case len(authored) == 0:
		return groupReason
	case len(authored) == 1:
		return soleSourceReason
	case len(shared) < 2:
		return exampleReason
	case !copies.canShare(shared):
		return separateReason
	case slices.ContainsFunc(shared, copies.isDocumentedCopy):
		return deliberateReason
	case copies.usesUnrelatedTypes(shared):
		return typesReason
	}
	return ""
}

// An example is read and run on its own, so it repeats what it needs.
var exampleFolder = regexp.MustCompile(`(?i)(?:^|/)(?:examples?|samples?)/`)

// Below such a folder the path spells a package name, and com.example is what project generators suggest.
var packagePath = regexp.MustCompile(`^((?:.*?/)?(?:src/[\w-]+/(?:java|kotlin)|com|org|net|io)/).*\.(?:java|kt)$`)

func isExample(file string) bool {
	folders := file
	if match := packagePath.FindStringSubmatch(file); match != nil {
		folders = match[1]
	}
	return !isScript(file) && exampleFolder.MatchString(folders)
}

// namedText is a file without its folder.
type namedText struct{ name, text string }

// vendoredTwins returns the files that a script keeps equal to an original of the group, in a folder named for copies.
func (copies *Judge) vendoredTwins(sites []site) map[string]bool {
	vendored := make(map[string]bool)
	for _, place := range sites {
		if vendorPath.MatchString(place.file) {
			vendored[path.Base(place.file)] = true
		}
	}
	if len(vendored) == 0 {
		return nil
	}
	originals := make(map[namedText]bool)
	for _, place := range sites {
		if name := path.Base(place.file); vendored[name] && !vendorPath.MatchString(place.file) {
			originals[namedText{name, copies.recentText(place.file)}] = true
		}
	}
	twins := make(map[string]bool)
	for _, place := range sites {
		if len(originals) > 0 && vendorPath.MatchString(place.file) {
			text := copies.recentText(place.file)
			twins[place.file] = text != "" && originals[namedText{path.Base(place.file), text}]
		}
	}
	return twins
}

// The comment has to give the reason or the intention. "Keep in sync" alone describes the problem that the rule reports.
var (
	deliberateCopy = regexp.MustCompile(`(?i)\b(?:intentional(?:ly)?|deliberate(?:ly)?|purposely|on purpose) (?:a )?(?:duplicat\w*|copied|copy\b|inlined|re-?implement\w*)` +
		`|\b(?:duplicat\w+|copied|copy|inlined) (?:[\w-]+ ){0,3}?(?:intentional|deliberate|on purpose)` +
		`|\b(?:duplicated|copied|inlined|copy of)\b[^.]{0,80}?\b(?:to avoid (?:a|an|the|adding|importing|depending|pulling|coupling)|(?:because|since|as) [^.]{0,40}?(?:can(?:no|')t|not) (?:import|depend|share|be imported))\b` +
		`|\bwhich [^.]{0,40}?can(?:no|')t (?:import|depend on)\b|\bshares? no (?:runtime )?(?:module|package|code)\b|\bduplicated byte[- ]for[- ]byte\b|\bvendored\s*,?\s*byte[- ](?:identical|for[- ]byte)\b|\bkeeps? its own copy\b`)
	copyMentions = []string{"duplicat", "cop", "inline", "import", "depend", "share", "vendor"}
)

const commentReach = 12

func (copies *Judge) isDocumentedCopy(place site) bool {
	text := copies.recentText(place.file)
	nearby := strings.Join(fileComments(place.file, text), "\n")
	if strings.EqualFold(path.Ext(place.file), ".py") {
		nearby += "\n" + packageDocstring(text)
	}
	if place.line > 0 {
		nearby += "\n" + commentAbove(text, place.line)
	}
	if nearby = strings.ToLower(nearby); !containsAny(nearby, copyMentions) {
		return false
	}
	return deliberateCopy.MatchString(commentBreak.ReplaceAllString(nearby, " "))
}

var commentBreak = regexp.MustCompile(`\s*\n[\s/*#]*`)

// commentAbove returns the comment lines that end right above a line.
func commentAbove(text string, line int) string {
	lines := strings.SplitN(text, "\n", line+1)
	if len(lines) < line {
		return ""
	}
	end := line - 1
	start := end
	for start > 0 && end-start < commentReach {
		above := strings.TrimSpace(lines[start-1])
		if !strings.HasPrefix(above, "//") && !strings.HasPrefix(above, "*") && !strings.HasPrefix(above, "/*") && !strings.HasPrefix(above, "#") {
			break
		}
		start--
	}
	return strings.Join(lines[start:end], "\n")
}

type recentFile struct{ file, text string }

// Findings about the same few files follow each other.
const maxRecentFiles = 16

// recentText keeps the last files, because each finding of a duplicate group reads all files of the group.
func (copies *Judge) recentText(file string) string {
	for _, known := range copies.recent {
		if known.file == file {
			return known.text
		}
	}
	text := copies.text(file)
	if len(copies.recent) == maxRecentFiles {
		copies.recent = copies.recent[1:]
	}
	copies.recent = append(copies.recent, recentFile{file, text})
	return text
}
