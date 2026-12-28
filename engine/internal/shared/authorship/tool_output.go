package authorship

import (
	"path"
	"slices"
	"strings"
)

const (
	statedReason   = "The comment at the top of this file says a tool generated it. Change the source or the generator instead."
	sealedReason   = "The comment at the top of this file says not to edit it. Change it where it comes from instead."
	folderReason   = "This file sits in a folder, or has a name, for tool output. Change the source or the generator instead."
	compiledReason = "This file contains the helper code that a compiler or bundler adds to its output. Review the original source."
	twinReason     = "This file is the compiled form of the source with the same name next to it. Review that source instead."
)

// Languages whose files can say in a comment that a tool wrote them.
var commentedExtensions = []string{
	".vue", ".svelte", ".py", ".go", ".rs", ".java", ".kt", ".cs", ".php", ".rb", ".c", ".cc", ".cpp", ".h", ".hpp", ".swift", ".dart", ".scala",
}

// Every tool puts its marks near the start or repeats them there. Reading a bundle of megabytes to its end adds
// nothing.
const markedBytes = 512 * 1024

// toolOutput returns why a tool wrote the file, or "".
func (copies *Judge) toolOutput(file string) string {
	if reason := copies.locatedOutput(file); reason != "" {
		return reason
	}
	stated, read := copies.stated[file]
	if !read {
		stated = statedOutput(file, copies.recentText(file))
		copies.stated[file] = stated
	}
	switch {
	case stated != "":
		return stated
	case copies.isExpectedOutput(file):
		return expectedReason
	case copies.isSnapshotInput(file):
		return snapshotInputReason
	case isPage(file) && copies.isFlutterBuildPage(file):
		return flutterReason
	case isPage(file) && copies.isSavedPage(file, copies.recentText(file)):
		return savedPageReason
	case isPage(file) && copies.isToolPage(file, copies.recentText(file)):
		return generatorReason
	case isPage(file) && copies.isRenderedPage(file):
		return renderedReason
	case isPlainScript(file) && copies.hasSourceTwin(file):
		return twinReason
	case isScript(file) && copies.isWritten(file):
		return writtenReason
	}
	return copies.builtPageReason(file)
}

func isScript(file string) bool {
	return slices.Contains(scriptExtensions, strings.ToLower(path.Ext(file)))
}

// carriesNotice tells whether a file of this language can say that a tool wrote it.
func carriesNotice(file string) bool {
	return isPage(file) || isScript(file) || slices.Contains(commentedExtensions, strings.ToLower(path.Ext(file)))
}

// locatedOutput judges what the folders of file prove, before anything reads the file.
func (copies *Judge) locatedOutput(file string) string {
	if reason := folderOutput(file); reason != "" {
		return reason
	}
	if copies.inSiteSnapshot(file) {
		return siteSnapshotReason
	}
	return ""
}

// folderOutput judges the path alone.
func folderOutput(file string) string {
	if carriesNotice(file) && (generatedFolder.MatchString(file) || builtFolder.MatchString(file) || generatedName.MatchString(file) && !eventFolder.MatchString(file)) {
		return folderReason
	}
	return ""
}

// statedOutput judges the text alone.
func statedOutput(file, text string) string {
	if text == "" || !carriesNotice(file) {
		return ""
	}
	if isPage(file) {
		if isGeneratedPage(text) {
			return generatorReason
		}
		return ""
	}
	if reason := headerStatement(text); reason != "" {
		return reason
	}
	if !isScript(file) {
		return ""
	}
	start := text[:min(len(text), markedBytes)]
	if isPlainScript(file) {
		switch {
		case hasOwnSourceMap(text), hasContentHash(file):
			return emittedReason
		case hasMark(start, bundleMarks), hasMark(start, compilerMarks), isEmscriptenOutput(start), isFlattened(start), isPacked(start):
			return compiledReason
		case isMinifiedBuild(file, text):
			return minifiedReason
		case isJoinedBundle(text), namesJoinedSources(start):
			return bundleReason
		}
	}
	if hasMark(start, clientMarks) {
		return compiledReason
	}
	return ""
}
