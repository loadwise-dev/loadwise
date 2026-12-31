package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	capturedReason   = "This page is kept with the docs or sample data and loads its files from a server root that this project does not hold, so it was captured elsewhere. Check what reads it before editing it."
	screenshotReason = "The comment at the top of this page says that it is only rendered to take a screenshot, so nobody reads the page itself. Change it only to change the picture."
)

// A folder of captures needs this many proven pages before one without a proof of its own counts too.
const minCapturedNeighbours = 3

var (
	// Test folders also hold the pages that a test server serves from its build output, so they do not count.
	docsFolder     = regexp.MustCompile(`(?i)(?:^|/)docs?/`)
	sampleFolder   = regexp.MustCompile(`(?i)(?:^|/)samples?(?:[-_]\w+)*[-_]data/`)
	loadedAsset    = regexp.MustCompile(`(?i)<(?:script\b[^>]*?\bsrc|link\b[^>]*?\bhref)[ \t]*=[ \t]*["']([^"'>]+)["']`)
	screenshotNote = regexp.MustCompile(`(?i)<!--\s*source (?:of|for) ([\w./-]+\.(?:png|jpe?g|webp))\b[^>]*?\bscreenshot\b`)
)

func (copies *Judge) isScreenshotSource(text string) bool {
	note := screenshotNote.FindStringSubmatch(firstBytes(text, headerBytes))
	return note != nil && len(copies.filesByName()[path.Base(note[1])]) > 0
}

// isCapturedPage recognises a page of another site that was saved as a sample without a browser's mark.
func (copies *Judge) isCapturedPage(file, text string) bool {
	// A page that somebody works on has code beside it, such as the server that opens it.
	if isTemplate(text) || !copies.isSampleFolder(file) || slices.ContainsFunc(copies.filesIn(path.Dir(file)), isScript) {
		return false
	}
	missing, held := copies.pageAssets(file, text)
	if missing > 0 {
		return held == 0
	}
	if held > 0 {
		return false
	}
	neighbours := 0
	for _, name := range copies.filesIn(path.Dir(file)) {
		other := path.Join(path.Dir(file), name)
		if other == file || !isPage(name) {
			continue
		}
		if absent, present := copies.pageAssets(other, copies.text(other)); absent > 0 && present == 0 {
			neighbours++
		}
	}
	return neighbours >= minCapturedNeighbours
}

// isSampleFolder wants pages that a browser saved around a page in the docs. Docs are often published as a site whose
// stylesheets a build writes, so files that are absent prove nothing there.
func (copies *Judge) isSampleFolder(file string) bool {
	if sampleFolder.MatchString(file) {
		return true
	}
	docs := docsFolder.FindStringIndex(file)
	if docs == nil {
		return false
	}
	folder := path.Dir(file) + "/"
	// Captures are sorted into folders by date or by kind.
	if parent := path.Dir(path.Dir(file)) + "/"; len(parent) > docs[1] {
		folder = parent
	}
	return copies.holdsSavedPage(folder)
}

func (copies *Judge) holdsSavedPage(folder string) bool {
	saved, checked := copies.savedTrees[folder]
	if !checked {
		saved = slices.ContainsFunc(copies.inventory(), func(file string) bool {
			return strings.HasPrefix(file, folder) && isPage(file) && copies.isSavedPage(file, copies.text(file))
		})
		copies.savedTrees[folder] = saved
	}
	return saved
}

// pageAssets counts the scripts and links of a page that name a file from a server root that the project does not hold,
// and those that it does hold. Icons are requested by browsers whether a project keeps them or not.
func (copies *Judge) pageAssets(file, text string) (missing, held int) {
	for _, match := range loadedAsset.FindAllStringSubmatch(text, -1) {
		address, _, _ := strings.Cut(match[1], "?")
		if strings.Contains(address, ":") || strings.HasPrefix(address, "//") || strings.HasSuffix(address, ".ico") || path.Ext(address) == "" {
			continue
		}
		switch {
		case copies.holdsAsset(file, address):
			held++
		case strings.HasPrefix(address, "/"):
			missing++
		}
	}
	return missing, held
}

func (copies *Judge) holdsAsset(file, address string) bool {
	if !strings.HasPrefix(address, "/") {
		return slices.Contains(copies.filesByName()[path.Base(address)], path.Join(path.Dir(file), address))
	}
	return slices.ContainsFunc(copies.filesByName()[path.Base(address)], func(other string) bool {
		return strings.HasSuffix("/"+other, address)
	})
}
