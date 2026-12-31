package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// mentionSource is how a text file can name a script that it loads without importing it.
type mentionSource int

const (
	noMentions mentionSource = iota
	// scriptMentions are JavaScript and component files: only their strings count.
	scriptMentions
	// configMentions are build files, configuration and programs in other languages.
	configMentions
	// templateMentions are markup, which also names components by tag.
	templateMentions
	// documentMentions are prose. Naming a file there is not using it, but a command that runs it is.
	documentMentions
	// styleMentions are style sheets, which name the scripts that Tailwind loads.
	styleMentions
)

var mentionSourceByExtension = extensionTable(map[mentionSource]string{
	scriptMentions: "js jsx ts tsx mjs cjs mts cts vue svelte astro coffee",
	configMentions: "json json5 jsonc yml yaml toml xml gradle kts tf hcl bzl bazel mk cmake ini cfg conf properties " +
		"sh bash zsh ps1 bat cmd clj cljs cljc py rb rake gemspec php cs java kt go rs ex exs webmanifest",
	templateMentions: "html htm xhtml hbs handlebars erb haml slim ejs pug jade twig liquid njk mustache cshtml jsp ftl phtml tmpl tpl j2 jinja gohtml aspx " +
		"vm vtl ftlh ftlx jspf tag tagx razor templ gotmpl gsp peb pebble latte mako marko hamlc mst",
	documentMentions: "md mdx",
	styleMentions:    "css",
})

func extensionTable(byKind map[mentionSource]string) map[string]mentionSource {
	table := map[string]mentionSource{}
	for kind, extensions := range byKind {
		for _, extension := range strings.Fields(extensions) {
			table["."+extension] = kind
		}
	}
	return table
}

var buildFileNames = map[string]bool{
	"Makefile": true, "makefile": true, "GNUmakefile": true, "Containerfile": true, "Jenkinsfile": true, "Procfile": true, "Justfile": true,
	"justfile": true, "Rakefile": true, "Earthfile": true, "Vagrantfile": true, "BUILD": true, "WORKSPACE": true,
}

// Lists of every file, records of the past and lists of what a tool should leave alone say nothing about use.
var listingWords = []string{
	"ignore", "lock.", "lockfile.", "shrinkwrap", "changelog", "change-log", "history.md", "knip", "fallow", "sonar", "baseline",
	"suppressions", "known-violations", "metafile", "stats", "coverage", ".min.", "-min.", ".d.",
}
var listingName = regexp.MustCompile(`^(?:[\w.-]*ignore|[\w.-]*lock(?:file)?\.(?:json[c]?|ya?ml)|npm-shrinkwrap\.json|change-?log[\w.-]*|history\.md|\.?(?:knip|fallow|sonar)[\w.-]*|[\w.-]*(?:baseline|suppressions|known-violations|metafile|stats|coverage)[\w.-]*\.(?:json|xml)|[\w.-]*[.-]min\.[cm]?js|[\w.-]+\.d\.[cm]?ts)$`)

func isListing(name string) bool {
	name = strings.ToLower(name)
	return slices.ContainsFunc(listingWords, func(word string) bool { return strings.Contains(name, word) }) && listingName.MatchString(name)
}

var generatedFolder = regexp.MustCompile(`(?i)(?:^|/)_*generated_*/`)

func inGeneratedFolder(file string) bool {
	return strings.Contains(file, "node_modules/") || strings.Contains(file, "__snapshots__/") ||
		(strings.Contains(file, "enerated") || strings.Contains(file, "GENERATED")) && generatedFolder.MatchString(file)
}

// dataFormats also hold the data of a project, of which there can be thousands of files.
const dataFormats = " .json .json5 .jsonc .yml .yaml .toml .xml .ini .cfg .conf .properties .md .mdx "

func isDataFile(file string) bool {
	return strings.Contains(dataFormats, " "+strings.ToLower(nodepath.Posix.Extname(file))+" ")
}

// maxConfigDepth is how many folders down configuration of another folder is still expected.
const maxConfigDepth = 3

func candidateFolders(candidates []*mentionCandidate) []string {
	folders := make([]string, len(candidates))
	for index, candidate := range candidates {
		folders[index] = candidate.folder
	}
	return folders
}

// mentionDocuments are the files worth reading: configuration sits near the root or above the files it is about, which
// are in the given folders.
func mentionDocuments(inventory []string, folders []string) []string {
	above := map[string]bool{}
	for _, folder := range folders {
		for ; !above[folder]; folder = nodepath.Posix.Dirname(folder) {
			above[folder] = true
		}
	}
	return filterFiles(inventory, func(file string) bool {
		return (strings.Count(file, "/") <= maxConfigDepth || !isDataFile(file) || above[nodepath.Posix.Dirname(file)]) &&
			mentionSourceOf(file) != noMentions
	})
}

// toolScript is a program without an extension, such as bin/import-orders. The scan does not read its imports.
var toolScript = regexp.MustCompile(`(?:^|/)(?:bin|scripts?|tools)/[\w-]+$`)

func mentionSourceOf(file string) mentionSource {
	name := nodepath.Posix.Basename(file)
	kind := mentionSourceByExtension[strings.ToLower(nodepath.Posix.Extname(name))]
	if kind == noMentions && (buildFileNames[name] || strings.Contains(name, "Dockerfile")) {
		kind = configMentions
	}
	if kind == noMentions && toolScript.MatchString(file) {
		kind = scriptMentions
	}
	if kind == noMentions || isListing(name) || inGeneratedFolder(file) {
		return noMentions
	}
	return kind
}
