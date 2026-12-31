package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	viewerReason = "This is the viewer page of an unpacked PDF.js release, with the build and its source map beside it. Check upstream before editing the copy."
	manualReason = "This page belongs to a released tool that sits in this folder with its archive and licence. Check upstream before editing the copy."
)

var (
	// The buttons of the viewer have a translation key or are switches without words. A button that the team added has no key.
	viewerButton   = regexp.MustCompile(`(?s)<button\b.*?</button>`)
	viewerControl  = regexp.MustCompile(`data-l10n-id|class="(?:toggle-button|clearInputButton)"`)
	viewerAddition = regexp.MustCompile(`(?i)<img\b|\son[a-z]+\s*=`)
	viewerScript   = regexp.MustCompile(`\bsrc="viewer\.m?js"`)
	releaseArchive = regexp.MustCompile(`(?i)\.(?:jar|zip|war|tgz|tar\.gz)$`)
	manualLicence  = regexp.MustCompile(`(?i)^(?:copying|licen[cs]e)(?:\.txt|\.md)?$`)
)

// releasedPage returns why a page came with a release that somebody else published, or "".
func (copies *Judge) releasedPage(file, text string) string {
	if !isPage(file) {
		return ""
	}
	switch {
	case copies.isReleasedViewer(file, text):
		return viewerReason
	case copies.isToolManual(file, text):
		return manualReason
	}
	return ""
}

// isReleasedViewer asks for the source map of the viewer, which only the release build writes: a project that develops
// its own viewer from that page keeps sources and no map. Teams also edit the released page itself, so the title and
// every control have to be those of the release.
func (copies *Judge) isReleasedViewer(file, text string) bool {
	if path.Base(file) != "viewer.html" || !strings.Contains(firstBytes(text, headerBytes), "Mozilla Foundation") ||
		!viewerScript.MatchString(text) || !hasReleasedControls(text) {
		return false
	}
	folder := copies.root + "/" + path.Dir(file) + "/"
	return copies.files.FileExists(folder+"viewer.mjs.map") || copies.files.FileExists(folder+"viewer.js.map")
}

func hasReleasedControls(text string) bool {
	return strings.Contains(text, "<title>PDF.js viewer</title>") && !viewerAddition.MatchString(text) &&
		!slices.ContainsFunc(viewerButton.FindAllString(text, -1), func(button string) bool { return !viewerControl.MatchString(button) })
}

// isToolManual wants the licence in the folder and the copyright line of the page to name the same outside holder, with
// the released archive beside them.
func (copies *Judge) isToolManual(file, text string) bool {
	folder := path.Dir(file)
	if folder == "." {
		return false
	}
	files := copies.filesIn(folder)
	licence := slices.IndexFunc(files, manualLicence.MatchString)
	if licence < 0 || !slices.ContainsFunc(files, releaseArchive.MatchString) {
		return false
	}
	licensed := licenseHolders(copies.text(path.Join(folder, files[licence])))
	signed := copyrightHolders(markupTag.ReplaceAllString(strings.ReplaceAll(firstBytes(text, originBytes), "&#169;", "©"), "\n"))
	return slices.ContainsFunc(signed, func(holder string) bool {
		return slices.Contains(licensed, holder) && !copies.identity().owns(holder)
	})
}
