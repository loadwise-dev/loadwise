package corerules

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Projects too large to read whole prove nothing about who loads a page.
const (
	maxReferenceSources = 8000
	referenceReaders    = 3
)

var referenceSourceName = regexp.MustCompile(`(?i)\.(?:html?|erb|php|twig|jinja2?|j2|ejs|hbs|mustache|vue|svelte|astro|[cm]?[jt]s|[jt]sx|coffee|py|rb|java|kts?|cs|go|json|ya?ml|xml|toml|mdx?|njk|liquid|haml|slim|pug|jade|jspx?|aspx?|cshtml|razor|ftl|gsp|phtml|tpl|latte|heex|eex|exs?|scala|swift|mm?|cpp|h|dart|rs|conf|rst|xul|webmanifest)$`)
var scriptName = regexp.MustCompile(`(?i)\.(?:[cm]?[jt]s|[jt]sx|coffee)$`)

// A frame or link inside a comment loads nothing.
var markupComment = regexp.MustCompile(`(?s)<!--.*?-->`)

// pageMention is one place where a file of the project writes the address of a page.
type pageMention struct {
	file, source string
	start        int
	address      string // in lower case
}

// projectReferences is what the files of one project say about its pages, read once per scan.
type projectReferences struct {
	mentions map[string][]pageMention // by lower-case file name, index pages by indexKey
	pages    map[string]bool          // the lower-case paths of all pages
	tails    map[string]int           // how many pages share a folder and file name
	// The last folder or name of every address without an extension, read when a framed page asks.
	bareAddresses func() map[string]bool
	framedNames   func() map[string]bool // properties whose value scripts load into frames
}

var projectReferencesKey = rule.NewKey[*sync.Map]("a11y.page-references")

func referencesOf(context *RuleContext, root string) *projectReferences {
	carrier, ok := context.FileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		return readProjectReferences(context.FileSystem, root)
	}
	shared := projectReferencesKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	read, _ := shared.LoadOrStore(root, sync.OnceValue(func() *projectReferences {
		return readProjectReferences(context.FileSystem, root)
	}))
	return read.(func() *projectReferences)()
}

// Folders of other people's code name none of the project's pages.
var unreadFolders = map[string]bool{"node_modules": true, ".git": true, "bower_components": true, "vendor": true}

// readProjectReferences returns nil when the project cannot be read whole, since the part left out may link the page.
func readProjectReferences(fileSystem vfs.FS, root string) *projectReferences {
	files, complete := referenceFiles(fileSystem, root)
	if !complete {
		return nil
	}
	sources := make([]string, len(files))
	parallel.For(len(files), referenceReaders, func(index int) {
		// A file over the size limit is a bundle or data, which this proof does not read.
		source, _ := system.ReadBoundedSource(fileSystem, files[index], "Page reference source")
		// Only a file that writes a page's extension is kept, so a large project is not held in memory.
		if strings.Contains(source, ".htm") {
			sources[index] = source
		}
	})
	references := &projectReferences{mentions: map[string][]pageMention{}, pages: map[string]bool{}, tails: map[string]int{},
		bareAddresses: sync.OnceValue(func() map[string]bool { return readBareAddresses(fileSystem, files) }),
		framedNames:   sync.OnceValue(func() map[string]bool { return readFramedNames(fileSystem, files) })}
	for index, file := range files {
		file = tspath.NormalizePath(file)
		if plainHtmlFile.Test(file) {
			references.pages[strings.ToLower(file)] = true
			references.tails[pageTail(file)]++
		}
		references.add(file, sources[index])
	}
	return references
}

func referenceFiles(fileSystem vfs.FS, root string) (files []string, complete bool) {
	complete = true
	err := fileSystem.WalkDir(root, func(file string, entry vfs.DirEntry, err error) error {
		switch {
		case err != nil:
			complete = false
		case entry.IsDir():
			if unreadFolders[entry.Name()] {
				return fs.SkipDir
			}
		case referenceSourceName.MatchString(entry.Name()):
			if len(files) == maxReferenceSources {
				complete = false
				return fs.SkipAll
			}
			files = append(files, file)
		}
		return nil
	})
	return files, complete && err == nil
}

func (references *projectReferences) add(file, source string) {
	if scriptName.MatchString(file) {
		source = withoutComments(source)
	}
	source = markupComment.ReplaceAllString(source, " ")
	for _, found := range pageAddresses(source) {
		address := strings.ToLower(source[found[0]:found[1]])
		name := tspath.GetBaseFileName(address)
		mention := pageMention{file, source, found[0], address}
		key := name
		if name == indexPage {
			key = mention.indexKey()
		}
		references.mentions[key] = append(references.mentions[key], mention)
	}
}

// pageAddresses finds each written path that ends in a page's extension. A pattern over whole files costs many times
// more than looking for the extension and reading the path back from it.
func pageAddresses(source string) (found [][2]int) {
	const extension = ".htm"
	for searched := 0; ; {
		dot := strings.Index(source[searched:], extension)
		if dot < 0 {
			return found
		}
		dot += searched
		searched = dot + len(extension)
		end := searched
		if end < len(source) && source[end] == 'l' {
			end++
		}
		if end < len(source) && isWordByte(source[end]) {
			continue
		}
		start := dot
		for start > 0 && (isNameByte(source[start-1]) || source[start-1] == '/' && source[start] != '/') {
			start--
		}
		found = append(found, [2]int{start, end})
	}
}

func isWordByte(letter byte) bool {
	return letter == '_' || letter >= '0' && letter <= '9' || letter >= 'a' && letter <= 'z' || letter >= 'A' && letter <= 'Z'
}

func isNameByte(letter byte) bool {
	return isWordByte(letter) || strings.IndexByte("@%.~-", letter) >= 0
}

const indexPage = "index.html"

// indexKey sorts the mentions of index pages by folder. A site has thousands of both, so each page must not look through
// all of them.
func (mention pageMention) indexKey() string {
	if path := mention.path(); path != indexPage {
		return pageTail(path)
	}
	return pageTail(tspath.CombinePaths(tspath.GetDirectoryPath(mention.file), indexPage))
}

// pageTail is the folder and the file name of a page, in lower case.
func pageTail(page string) string {
	return strings.ToLower(tspath.GetBaseFileName(tspath.GetDirectoryPath(page)) + "/" + tspath.GetBaseFileName(page))
}

// A shared partial may link a page by its bare name from any folder. A list of files to copy leads nobody there.
var leadsPeople = regexp.MustCompile(`(?i)(?:href|\bto|action|url|link|open|location(?:\.\w+)?|redirect\w*|assign|replace|navigate|push)["']?\s*[=:(][^;\n<>]*$|\]\([^()\s]*$`)

// everyMention: the project names the page, every place that may do so holds, and no address without the file name
// leads to it. Another page with the same folder and name leaves it open which of the two is meant.
func (references *projectReferences) everyMention(page string, holds func(pageMention) bool) bool {
	name, tail := strings.ToLower(tspath.GetBaseFileName(page)), pageTail(page)
	if references.tails[tail] > 1 {
		return false
	}
	named, key := false, name
	if name == indexPage {
		key = tail
	}
	for _, mention := range references.mentions[key] {
		if mention.file == page {
			continue
		}
		names := mention.names(page, name, tail)
		if !names && (name == indexPage || references.pages[mention.target()] || !leadsPeople.MatchString(before(mention, longestCallContext))) {
			continue
		}
		if !holds(mention) {
			return false
		}
		named = named || names
	}
	return named
}

// target is the file that a relative address leads to.
func (mention pageMention) target() string {
	return strings.ToLower(tspath.NormalizePath(tspath.CombinePaths(tspath.GetDirectoryPath(mention.file), mention.address)))
}

// path is the address without its host and without the dots and slashes in front.
func (mention pageMention) path() string {
	address := mention.address
	// The address of another host starts with the second slash of `//host/`.
	if strings.HasPrefix(address, "/") && mention.start > 0 && mention.source[mention.start-1] == '/' {
		_, address, _ = strings.Cut(address[1:], "/")
	}
	return strings.TrimLeft(address, "./")
}

// names: a relative name without a folder reaches only pages beside its file, one from the root of a site or a host
// reaches any page whose path ends so, and one with a folder has to agree with the page's folder. An index page is
// only told apart by its folder.
func (mention pageMention) names(page, name, tail string) bool {
	rooted, cleaned := strings.HasPrefix(mention.address, "/"), mention.path()
	switch {
	case cleaned == name:
		return rooted && name != indexPage || tspath.GetDirectoryPath(mention.file) == tspath.GetDirectoryPath(page)
	case strings.HasSuffix(cleaned, "/"+tail) || cleaned == tail:
		return true
	}
	return rooted && strings.HasSuffix(strings.ToLower(page), "/"+cleaned)
}

// A server gives an index page for the address of its folder, and many give `/story` for story.html.
func (references *projectReferences) isLinkedWithoutFileName(page string) bool {
	folder, name := path.Split(pageTail(page))
	if stem := strings.TrimSuffix(strings.TrimSuffix(name, "l"), ".htm"); stem != "index" {
		return references.bareAddresses()[stem]
	}
	return references.bareAddresses()[strings.TrimSuffix(folder, "/")]
}

// bareAddress ends in a folder or a name without an extension: `/story`, `../story/`, `story/?lang=en`.
var bareAddress = regexp.MustCompile(`(?:/([\w@%~-]+)/?|['"\x60(]([\w@%~-]+)/)(?:[?#][^'"\x60\s()]*)?['"\x60)]`)

func readBareAddresses(fileSystem vfs.FS, files []string) map[string]bool {
	perFile := make([][]string, len(files))
	parallel.For(len(files), referenceReaders, func(index int) {
		source, _ := system.ReadBoundedSource(fileSystem, files[index], "Page reference source")
		for _, found := range bareAddress.FindAllStringSubmatch(source, -1) {
			perFile[index] = append(perFile[index], strings.ToLower(found[1]+found[2]))
		}
	})
	addresses := map[string]bool{}
	for _, name := range slices.Concat(perFile...) {
		addresses[name] = true
	}
	return addresses
}
