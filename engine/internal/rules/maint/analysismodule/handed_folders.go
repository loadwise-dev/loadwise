package analysismodule

import (
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const goTestDataReason = "This file is in a `testdata` folder of a Go module, which holds test fixtures and the scripts that make them, so no import of it is expected."

// folderLoader is a library that loads every module of the folder that it is given in this form.
type folderLoader struct {
	module string
	folder *regexp.Regexp
	// An option that narrows what is loaded: with one, the folder alone proves nothing.
	narrowing *regexp.Regexp
	// @fastify/autoload takes only the index file of a folder that has one.
	indexOnly bool
}

// The folder is literal and starts at the file that names it: `path.join(__dirname, 'routes')` or `__dirname + '/routes'`.
const besideThisFile = `\s*:\s*(?:(?:path\s*\.\s*)?(?:join|resolve)\s*\(\s*__dirname\s*,\s*['"]([\w./-]+)['"]\s*\)|__dirname\s*\+\s*['"]([\w./-]+)['"])`

var (
	autoloadNarrowing = regexp.MustCompile(`\b(?:ignorePattern|ignoreFilter|matchFilter|maxDepth|indexPattern|scriptPattern)\s*:`)
	folderLoaders     = []folderLoader{
		{module: "express-openapi", folder: regexp.MustCompile(`\bpaths` + besideThisFile)},
		{module: "@fastify/autoload", folder: regexp.MustCompile(`\bdir` + besideThisFile), narrowing: autoloadNarrowing, indexOnly: true},
		{module: "fastify-autoload", folder: regexp.MustCompile(`\bdir` + besideThisFile), narrowing: autoloadNarrowing, indexOnly: true},
		{module: "require-all", folder: regexp.MustCompile(`\bdirname` + besideThisFile), narrowing: regexp.MustCompile(`\b(?:filter|excludeDirs|recursive)\s*:`)},
	}
)

var scriptFile = regexp.MustCompile(`\.[cm]?[jt]s$`)

type handedFolder struct {
	path, reason string
	indexOnly    bool
}

var indexFile = regexp.MustCompile(`^index\.[cm]?[jt]s$`)

// takes is whether the loader loads this file of its folder.
func (folder handedFolder) takes(file string, indexFolders map[string]bool) bool {
	if !strings.HasPrefix(file, folder.path+"/") {
		return false
	}
	return !folder.indexOnly || indexFile.MatchString(nodepath.Posix.Basename(file)) || !indexFolders[nodepath.Posix.Dirname(file)]
}

func foldersWithIndex(inventory []string) map[string]bool {
	folders := map[string]bool{}
	for _, file := range inventory {
		if indexFile.MatchString(nodepath.Posix.Basename(file)) {
			folders[nodepath.Posix.Dirname(file)] = true
		}
	}
	return folders
}

// inGoTestData is whether the file is below a `testdata` folder of a Go module. In other languages the name means nothing.
func inGoTestData(project scannedProject, file string) bool {
	above, _, found := strings.Cut("/"+file, "/testdata/")
	if !found {
		return false
	}
	for folder := strings.TrimPrefix(above, "/"); ; folder = nodepath.Posix.Dirname(folder) {
		if project.fileSystem.FileExists(path.Join(project.root, folder, "go.mod")) {
			return true
		}
		if folder == "" || folder == "." {
			return false
		}
	}
}

// explainHandedFolders hides the unused files of a folder that a script above it gives to such a library.
func explainHandedFolders(project scannedProject, inventory []string, unused []*rule.Finding) {
	above := map[string]bool{}
	for _, finding := range unused {
		if finding.RuleID() != "unreferenced-file" {
			continue
		}
		if inGoTestData(project, finding.File()) {
			hideUnused(finding, goTestDataReason)
		}
		for folder := nodepath.Posix.Dirname(finding.File()); !above[folder]; folder = nodepath.Posix.Dirname(folder) {
			above[folder] = true
		}
	}
	if len(above) == 0 {
		return
	}
	var handed []handedFolder
	for _, file := range inventory {
		if above[nodepath.Posix.Dirname(file)] && scriptFile.MatchString(file) {
			handed = append(handed, foldersHandedBy(file, readSmallFile(project.fileSystem, project.root, file))...)
		}
	}
	if len(handed) == 0 {
		return
	}
	indexFolders := foldersWithIndex(inventory)
	for _, finding := range unused {
		if finding.RuleID() != "unreferenced-file" || finding.String("contextualReason") != "" {
			continue
		}
		for _, folder := range handed {
			if folder.takes(finding.File(), indexFolders) {
				hideUnused(finding, folder.reason)
				break
			}
		}
	}
}

func foldersHandedBy(file, text string) []handedFolder {
	var handed []handedFolder
	for _, loader := range folderLoaders {
		if !strings.Contains(text, "'"+loader.module+"'") && !strings.Contains(text, `"`+loader.module+`"`) {
			continue
		}
		if loader.narrowing != nil && loader.narrowing.MatchString(text) {
			continue
		}
		for _, found := range loader.folder.FindAllStringSubmatch(text, -1) {
			folder := path.Join(nodepath.Posix.Dirname(file), found[1]+found[2])
			handed = append(handed, handedFolder{path: folder, indexOnly: loader.indexOnly, reason: "`" + file + "` gives this folder to " + loader.module + ", which loads its files by their path, so no import is expected."})
		}
	}
	return handed
}
