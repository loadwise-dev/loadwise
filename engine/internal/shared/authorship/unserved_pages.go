package authorship

import (
	"path"
	"slices"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	unservedReason = "The readme beside this page says that these files are never served to people. Check which tool reads the page before changing it."
	fillerReason   = "The title of this page is Latin placeholder text, so it is a sample for a tool or a test. Check whether people open it."
)

var (
	readmeFile = regexp.MustCompile(`(?i)^readme(?:\.(?:md|markdown|txt|rst))?$`)
	// The statement has to be about the files of the folder and end with the audience: "These files won't be served to users".
	// Other pages are not served to users until they sign in, or are mailed to them.
	neverServed = regexp.MustCompile(`(?i)\b(?:these|the|all|this|our) (?:[\w-]+ )?(?:files?|pages?|folder|directory) (?:(?:is|are) (?:not|never)|(?:is|are)n['’]t|will (?:not|never) be|won['’]t be) (?:ever |actually )?served to (?:the )?(?:end[- ]?)?(?:users?|visitors?|people|anyone|customers?|public)(?:\s*[.!]?\s*$|\s*[.!](?:\s|$)|\s*\n\s*\n|\s+so (?:their|its)\b)`)
	fillerTitle = regexp.MustCompile(`(?i)<title>\s*(?:lorem\s+ipsum|neque\s+porro\s+quisquam)\b`)
)

// unservedPage returns why nobody who uses the product opens this page, or "".
func (copies *Judge) unservedPage(file, text string) string {
	if fillerTitle.MatchString(firstBytes(text, headerBytes)) {
		return fillerReason
	}
	if copies.isScreenshotSource(text) {
		return screenshotReason
	}
	folder := path.Dir(file)
	// The readme of a project speaks of its sources and builds, not of the pages beside it.
	if folder == "." {
		return ""
	}
	unserved, checked := copies.unserved[folder]
	if !checked {
		unserved = slices.ContainsFunc(copies.filesIn(folder), func(name string) bool {
			return readmeFile.MatchString(name) && neverServed.MatchString(firstBytes(copies.text(path.Join(folder, name)), originBytes))
		})
		copies.unserved[folder] = unserved
	}
	if unserved {
		return unservedReason
	}
	return ""
}
