package authorship

import (
	"path"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	flutterReason       = "This page sits beside main.dart.js and the Flutter service worker, so a Flutter web build wrote this folder. Change web/index.html in the Flutter source and build again."
	snapshotInputReason = "A snapshot test records its output from this file, so it is test input. Check the test before changing it."
	minifiedReason      = "This script is minified and sits in a dist or build folder, so a build tool wrote it. Review the original source."
	savedPageReason     = "A browser saved this page from another site, and it is kept with the docs or tests. Check what reads it before editing it."
)

// In a Flutter project web/index.html is source, and no compiled Dart lies beside it. Plain Dart can compile next to a
// hand-written page, so the service worker has to be there too.
func (copies *Judge) isFlutterBuildPage(file string) bool {
	if path.Base(file) != "index.html" {
		return false
	}
	folder := copies.root + "/" + path.Dir(file) + "/"
	return copies.files.FileExists(folder+"main.dart.js") && copies.files.FileExists(folder+"flutter_service_worker.js")
}

// isSnapshotInput recognises case.js beside case.js.snap. Snapshot tools name the input they recorded from, which tells
// such a pair from a module that only has a snapshot file of a similar name.
func (copies *Judge) isSnapshotInput(file string) bool {
	recorded := copies.root + "/" + file
	// Biome, and Rome before it, write the output of Prettier for one input into this file.
	if copies.files.FileExists(recorded + ".prettier-snap") {
		return true
	}
	if !copies.files.FileExists(recorded + ".snap") {
		return false
	}
	return namesInstaInput(firstBytes(copies.text(file+".snap"), headerBytes), path.Base(file))
}

// namesInstaInput reads the front matter that the insta library writes.
func namesInstaInput(snapshot, name string) bool {
	front, found := strings.CutPrefix(strings.ReplaceAll(snapshot, "\r\n", "\n"), "---\nsource: ")
	if !found {
		return false
	}
	front, _, found = strings.Cut(front, "\n---\n")
	if !found {
		return false
	}
	for line := range strings.Lines(front) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
		if (key == "expression" && value == name) || (key == "info" && path.Base(value) == name) {
			return true
		}
	}
	return false
}

var (
	// Browsers write this mark into a saved page, with the length of the address before it.
	savedFromSite = regexp.MustCompile(`<!-- saved from url=\(\d{4}\)https?://([^/\s>]+)`)
	// A page that a browser saved can also be a page that the project serves and edits, so only reference folders count.
	referenceFolder = regexp.MustCompile(`(?i)(?:^|/)(?:docs?|tests?|testdata|test[-_](?:data|assets|files)|fixtures?)/`)
)

func (copies *Judge) isSavedPage(file, text string) bool {
	folder := referenceFolder.FindStringIndex(file)
	// A docs folder with a front page is published as a site, and its pages are then the project's to fix.
	if folder == nil || copies.files.FileExists(copies.root+"/"+file[:folder[1]]+"index.html") {
		return false
	}
	saved := savedFromSite.FindStringSubmatch(firstBytes(text, headerBytes))
	return saved != nil && !strings.HasPrefix(saved[1], "localhost") && !strings.HasPrefix(saved[1], "127.")
}

var buildFolder = regexp.MustCompile(`(?:^|/)(?:dist|build)/`)

const (
	minifiedLine    = 500
	minifiedPercent = 80
	// Minified code calls something at least this often. A table of strings or an embedded file does not.
	minifiedCallDistance = 200
)

// isMinifiedBuild covers bundles whose names carry no hexadecimal hash. A build folder can also hold scripts that
// people write, among them ones with a long table or template on a line, so packed lines have to make up most of it.
func isMinifiedBuild(file, text string) bool {
	if !buildFolder.MatchString(file) {
		return false
	}
	packed, calls := 0, 0
	for line := range strings.Lines(text) {
		if len(line) > minifiedLine {
			packed += len(line)
			calls += strings.Count(line, "(")
		}
	}
	// Besides its packed lines a minified file has only a banner or the lines of template literals.
	return packed > len(text)*minifiedPercent/100 && calls > packed/minifiedCallDistance
}
