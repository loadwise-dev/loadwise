package authorship

import (
	"encoding/json"
	"path"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	h5pReason           = "This folder is an installed H5P library, named after its machine name and release. Check upstream before editing the copy."
	templateGuideReason = "This documentation page came with a dashboard template, which its title names. Check upstream before editing the copy."
)

var (
	// The documentation pages of a template keep its maker in their title. A team also keeps that title on the pages of
	// its own application, so only the documentation folder counts.
	templateGuidePath  = regexp.MustCompile(`(?:^|/)documentation/[\w-]+\.html$`)
	templateGuideTitle = regexp.MustCompile(`<title>[^<\n]*\bDashboard\b[^<\n]* by Creative Tim</title>`)
)

func (copies *Judge) isTemplateGuide(file, text string) bool {
	return templateGuidePath.MatchString(file) && templateGuideTitle.MatchString(firstBytes(text, markedBytes)) &&
		!copies.identity().names["creativetim"]
}

// H5P.Accordion-1.0: the H5P runtime installs each library under its machine name and version.
var h5pFolder = regexp.MustCompile(`^(H5P(?:Editor)?\.[\w.]+)-\d+\.\d+$`)

func (copies *Judge) readJSON(file string, target any) bool {
	text := copies.text(file)
	return text != "" && json.Unmarshal([]byte(text), target) == nil
}

// isH5PLibrary leaves out the libraries that the project writes itself: a developer keeps them in such a folder too.
func (copies *Judge) isH5PLibrary(folder string) bool {
	match := h5pFolder.FindStringSubmatch(path.Base(folder))
	var library struct{ MachineName, Author string }
	return match != nil && copies.readJSON(folder+"/library.json", &library) && library.MachineName == match[1] && library.Author != "" &&
		!copies.identity().owns(strings.ToLower(library.Author)) && !copies.identity().names[productName(library.MachineName)]
}
