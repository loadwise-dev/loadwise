package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const upstreamListedReason = "An UPSTREAM.md of this repository says that this folder is copied from another project and updated by copying it again. Change it upstream instead."

var (
	bundledFrom = regexp.MustCompile(`(?i)\b(?:bundled|vendored|copied|synced|imported)\s+(?:directly\s+)?from\s+[^\n]{0,80}?https?://(?:www\.)?(?:github|gitlab)\.com/([\w.-]+)/([\w.-]+)`)
	copiedAgain = regexp.MustCompile(`(?i)\bre-?(?:copy|copying|sync|syncing|vendor|import)\b|\b(?:copy|sync) (?:it )?(?:again )?from upstream\b`)
	// Notes about a copy that the project changes or no longer updates.
	ownChanges  = regexp.MustCompile(`(?i)\b(?:local(?:ly)?|modified|patched|forked|diverged|adapt(?:ed|ations?)|derived)\b|\b(?:our|own|custom)\s+(?:\w+\s+)?(?:changes?|modifications?|patch(?:es)?|edits?|fixes|fork|version)\b|\b(?:not|never|don['’]t|no longer)\s+(?:be\s+)?(?:re-?)?(?:copy|copied|sync|synced|vendor|import)`)
	exception   = regexp.MustCompile(`(?i)\b(?:not|never|except|excluded?|excluding|without|removed|own|our|local|custom)\b`)
	listHeading = regexp.MustCompile(`(?i)^#+\s.*\b(?:folders?|director(?:y|ies))\b`)
	codeName    = regexp.MustCompile("`([\\w.-]+)`")
)

// inListedUpstream tells whether an UPSTREAM.md covers file: the folders that the note lists, when its own is among them.
func (copies *Judge) inListedUpstream(file string) bool {
	covered := copies.listedUpstreams()
	for folder := path.Dir(file); folder != "." && folder != "/"; folder = path.Dir(folder) {
		if covered[folder] {
			return true
		}
	}
	return false
}

func (copies *Judge) listedUpstreams() map[string]bool {
	if copies.upstreams != nil {
		return copies.upstreams
	}
	copies.upstreams = map[string]bool{}
	for _, note := range copies.filesByName()["UPSTREAM.md"] {
		text := firstBytes(copies.text(note), besideBytes)
		source := bundledFrom.FindStringSubmatch(text)
		folder := path.Dir(note)
		if folder == "." || source == nil || !copiedAgain.MatchString(text) || ownChanges.MatchString(text) || copies.identity().names[productName(strings.TrimSuffix(source[2], ".git"))] {
			continue
		}
		names := listedFolders(text)
		// A list without the folder of the note names folders inside the copy, or in the other repository.
		if !slices.Contains(names, path.Base(folder)) {
			continue
		}
		for _, name := range names {
			copies.upstreams[path.Join(path.Dir(folder), name)] = true
		}
	}
	return copies.upstreams
}

// listedFolders returns the names in code spans below a heading about the folders of the copy.
func listedFolders(text string) []string {
	names, listing := []string{}, false
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, "#") {
			listing = listHeading.MatchString(line) && !exception.MatchString(line)
			continue
		}
		if !listing || exception.MatchString(line) {
			continue
		}
		for _, name := range codeName.FindAllStringSubmatch(line, -1) {
			if name[1] != "." && name[1] != ".." {
				names = append(names, name[1])
			}
		}
	}
	return names
}
