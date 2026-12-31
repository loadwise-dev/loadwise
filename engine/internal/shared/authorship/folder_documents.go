package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	statedFolderReason = "The readme of this folder says that its code was copied from another project. Check upstream before editing the copy."
	documentsReason    = "This folder holds another project's readme with its licence or changelog. Check upstream before editing the copy."
	licensedMainReason = "The licence and the main file of this folder name the same outside author. Check upstream before editing the copy."
)

var (
	originFile = regexp.MustCompile(`(?i)^(?:readme(?:\.(?:md|markdown|txt|rst|html?|chromium))?|vendor(?:ed|ing)?\.(?:md|txt))$`)
	// The record that Chromium asks for beside each library, and that projects keep when they copy one from there.
	originRecord = regexp.MustCompile(`(?m)^URL:[ \t]*https?://\S+`)
	// "# Vendoring Quay Grid into the shop", "# Vendored Quaygrid". The name of the library starts with a capital or marks a
	// package: "# Vendoring scripts" is a guide.
	vendoredTitle = regexp.MustCompile("^(?:[Vv]endored:?\\s+([`@\\p{Lu}][^\\n]*)|[Vv]endoring\\s+([`@\\p{Lu}][^\\n]*?)\\s+into\\s)")
	// "Vendored from https://github.com/...", "This folder is an unmodified copy of ...". Further down, a readme speaks of parts
	// of the folder or of other folders.
	vendoredOpening = regexp.MustCompile(`(?i)^(?:(?:vendored|copied)\s+(?:verbatim\s+|directly\s+)?from|this (?:directory|folder) is an? (?:vendored|verbatim|unmodified|unchanged) copy of)\s[^\n]{0,80}?https?://(?:www\.)?(?:github\.com|gitlab\.com|bitbucket\.org)/[\w.-]+/[\w.-]+`)
	// "I included it directly because..." beside a title and link to an outside repository.
	directInclusion = regexp.MustCompile(`(?i)\b(?:included|copied|vendored|committed|checked\s+in|dropped|placed)\s+(?:it\s+|this\s+|the\s+(?:source|code|library|files?|package|module)\s+)?directly\b`)
	// "This is a stripped down version of the `foo` library."
	subsetLibrary = regexp.MustCompile("(?i)\\b(?:this|these|the\\s+(?:files?|code|folder|directory|components?))\\s+(?:is|are|holds?|contains?)\\s+an?\\s+(?:stripped[- ]down|slimmed[- ]down|trimmed|minimal|partial)\\s+(?:version|copy|subset)\\s+of\\s+(?:the\\s+)?`?([\\w@/.:-]+)`?\\s+(?:library|package|repo(?:sitory)?|project)\\b")
	strippedDown  = regexp.MustCompile(`(?i)\bstripped[- ]down\b`)
	// The team changes such a copy to suit itself, so a finding in it is theirs to act on.
	adoptedCopy = regexp.MustCompile(`(?i)\blocal(?:ly)?\s+(?:modif|patch|chang|edit)|\bmodifications?\s+(?:from|to)\b|\bchanges?\s+(?:from|to|since)\s+(?:the\s+)?(?:upstream|original|copy)|\bpatched\b|\bported\s+since\b|\bstrip(?:ped)?\b|\b(?:adjusted|owned|we own)\b|\bdiverge`)
	// The field for it in a Chromium record, which also exists when there is nothing to say.
	modificationField = regexp.MustCompile(`(?im)^[#*\s]*local modifications?:[*\s]*([^\s*][^\n]*)?`)
	noModification    = regexp.MustCompile(`(?i)^(?:none|n/?a|not applicable|nothing|no(?:\s+(?:changes|modifications))?)[.\s]*$`)
	frozenCopy        = regexp.MustCompile(`(?i)\bcopy\s+is\s+frozen\b|\bunchanged\s+from\s+upstream\b|\bwill\s+not\s+track\s+upstream\b`)
	// People who say that they forked a library maintain the fork.
	maintainedFork = regexp.MustCompile(`(?i)\bfork(?:ed)?\s+(?:of|from)\b|\bvendored\s+fork\b`)

	changelogFile = regexp.MustCompile(`(?i)^(?:change-?log|changes|history|whatsnew)(?:\.(?:md|markdown|txt|rst|html?))?$`)
	pageHeading   = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	markupTag     = regexp.MustCompile(`<[^>]*>`)
	// A badge, a picture or a comment above the title of a readme.
	aboveTitle = regexp.MustCompile(`^\s*(?:<|\[!|!\[|$)`)
	authorLine = regexp.MustCompile(`(?im)^[\s/*#]*@?author\s*:?\s+\S`)
	// adamoss.github.io/quaygrid names the owner and the repository as well as github.com/adamoss/quaygrid does.
	projectPages = regexp.MustCompile(`(?i)https?://([\w-]+)\.github\.(?:io|com)/([\w.-]+)`)
	// The terms themselves. A team that only credits a library names its licence.
	licenseTerms = regexp.MustCompile(`(?i)\bpermission\s+is\s+hereby\s+granted\b|\bredistribution\s+and\s+use\b|\bendorse\s[^.]{0,40}\bproducts\s+derived\s+from\s+this\s+software\b`)
	homeLine     = regexp.MustCompile(`(?im)^[\s/*#]*(?:project|home ?page|website|url)\s*:\s*https?://(?:www\.)?([\w-]+)\.`)
)

// A folder with one of these is a package that the project builds itself. Its licence and changelog can be the project's.
var packageFiles = []string{"package.json", "composer.json", "go.mod", "pom.xml", "build.gradle", "build.gradle.kts", "Cargo.toml", "setup.py", "pyproject.toml"}

const (
	originBytes = 32 * 1024
	// "After the Deadline for editors" is titled after its home page.
	maxTitleWords = 4
	minTitleName  = 5
)

// originDocument is a readme or a VENDOR.md.
type originDocument struct{ name, title, text string }

// documentedOrigin reads what the documents of a folder say about the origin of everything below it, or "".
func (copies *Judge) documentedOrigin(folder string) string {
	files := copies.filesIn(folder)
	documents := []originDocument{}
	for _, name := range files {
		if originFile.MatchString(name) {
			text := strings.ReplaceAll(firstBytes(copies.text(folder+"/"+name), originBytes), "\r\n", "\n")
			documents = append(documents, originDocument{name, readmeTitle(name, text), text})
		}
	}
	switch {
	case slices.ContainsFunc(documents, copies.isOriginRecord):
		return statedFolderReason
	case slices.ContainsFunc(documents, func(document originDocument) bool { return maintainedFork.MatchString(document.text) }):
		return ""
	case slices.ContainsFunc(documents, func(document originDocument) bool { return copies.saysVendored(folder, document) }):
		return statedFolderReason
	case slices.ContainsFunc(documents, func(document originDocument) bool { return copies.saysSubsetLibrary(folder, document) }):
		return statedFolderReason
	case slices.ContainsFunc(files, func(name string) bool { return slices.Contains(packageFiles, name) }):
		return ""
	case slices.ContainsFunc(documents, func(document originDocument) bool { return saysAdopted(document.text) }):
		return ""
	}
	return copies.licensedOrigin(folder, files, documents)
}

// licensedOrigin recognises a library by the documents that its author publishes with it. The project's own integration with
// a service is titled after that service too, so somebody outside has to be named.
func (copies *Judge) licensedOrigin(folder string, files []string, documents []originDocument) string {
	holders, licensed := copies.folderLicense(folder)
	if slices.ContainsFunc(holders, copies.identity().owns) {
		return ""
	}
	hasChangelog := slices.ContainsFunc(files, changelogFile.MatchString)
	reason := ""
	if !licensed {
		holders = copies.readmeAuthors(documents)
	}
	if !licensed && len(holders) > 0 {
		reason = documentsReason
	} else if slices.ContainsFunc(documents, func(document originDocument) bool {
		return (licensed || hasChangelog && licenseWord.MatchString(document.text)) && copies.namesOutsideLibrary(folder, document, holders)
	}) {
		reason = documentsReason
	} else if len(holders) > 0 && copies.mainNamesHolder(folder, files, holders) {
		reason = licensedMainReason
	}
	if reason == "" {
		return ""
	}
	code := copies.codeBelow(folder)
	isLarge := len(code) > maxLibraryFiles
	if !isLarge && copies.worksWithProject(folder, code) {
		return ""
	}
	if reason == documentsReason && (isLarge || !libraryPath.MatchString(path.Dir(folder)+"/") && !vendorPath.MatchString(path.Dir(folder)+"/")) {
		copies.documented[folder] = holders
		return ""
	}
	if isLarge {
		return ""
	}
	return reason
}

// carriesDocumentedNotice covers a folder that began as somebody's template or plugin outside the folders for libraries, and
// a library too large to read. The project adds its own files there, so only those with the notice of the licence's holder
// are copies.
func (copies *Judge) carriesDocumentedNotice(file, text string) bool {
	for folder := path.Dir(file); folder != "." && folder != "/"; folder = path.Dir(folder) {
		holders := copies.documented[folder]
		if len(holders) == 0 {
			continue
		}
		notice := strings.Join(fileComments(file, text), "\n")
		if slices.ContainsFunc(holderNames(notice), func(holder string) bool { return slices.Contains(holders, holder) }) {
			return !saysChanged(notice)
		}
	}
	return false
}

// saysChanged tells whether a notice says that somebody changed the file, apart from what licences and libraries say
// about themselves.
func saysChanged(notice string) bool {
	return isLocalWork(lineage.ReplaceAllString(licenseClause.ReplaceAllString(notice, ""), ""))
}

// Enough for the libraries that people copy by hand, and quick to read once.
const maxLibraryFiles = 400

// codeBelow returns the files of a folder that can use the project.
func (copies *Judge) codeBelow(folder string) []string {
	return slices.DeleteFunc(slices.Clone(copies.filesBelow(folder)), func(file string) bool { return !carriesNotice(file) })
}

// worksWithProject tells whether the code of a folder uses the project, or the package that the folder is named after.
func (copies *Judge) worksWithProject(folder string, code []string) bool {
	return slices.ContainsFunc(code, func(file string) bool {
		return copies.usesProject(folder, file) || usesPackageNamed(copies.text(file), path.Base(folder))
	})
}

// saysAdopted tells whether a readme says that the team changed the code. What a library says about its own history does
// not count.
func saysAdopted(text string) bool {
	text = licenseClause.ReplaceAllString(text, "")
	if field := modificationField.FindStringSubmatch(text); field != nil {
		if field[1] != "" && !noModification.MatchString(field[1]) {
			return true
		}
		text = strings.Replace(text, field[0], "", 1)
	}
	return adoptedCopy.MatchString(text) || isLocalWork(lineage.ReplaceAllString(text, ""))
}

func (copies *Judge) isOriginRecord(document originDocument) bool {
	return strings.EqualFold(path.Ext(document.name), ".chromium") && originRecord.MatchString(document.text) && !saysAdopted(document.text) && !copies.linksOwnRepository(document.text)
}

func (copies *Judge) saysVendored(folder string, document originDocument) bool {
	if copies.isWorkspace(folder) {
		return false
	}
	_, body, _ := strings.Cut(document.text, document.title)
	direct := directInclusion.MatchString(body) && copies.titledAfterOutsideRepo(folder, document)
	if !direct && !copies.isVendoredTitle(folder, document.title) && !vendoredOpening.MatchString(document.title) && !vendoredOpening.MatchString(strings.TrimSpace(body)) {
		return false
	}
	return foreignSource.MatchString(document.text) && !copies.linksOwnRepository(firstBytes(document.text, headerBytes)) &&
		(!saysAdopted(document.text) || frozenCopy.MatchString(document.text))
}

func (copies *Judge) titledAfterOutsideRepo(folder string, document originDocument) bool {
	folderName := productName(path.Base(folder))
	if len(folderName) < 3 || !copies.namesLibrary(path.Base(folder)) {
		return false
	}
	return slices.ContainsFunc(hostedSource.FindAllStringSubmatch(document.text, -1), func(match []string) bool {
		repo := strings.TrimSuffix(match[2], ".git")
		return !copies.identity().owns(strings.ToLower(match[1])) && productName(repo) == folderName && productName(document.title) == folderName
	})
}

func (copies *Judge) saysSubsetLibrary(folder string, document originDocument) bool {
	if copies.isWorkspace(folder) || !copies.namesLibrary(path.Base(folder)) {
		return false
	}
	match := subsetLibrary.FindStringSubmatch(document.text)
	if match == nil || productName(match[1]) != productName(path.Base(folder)) {
		return false
	}
	withoutSubsetWord := strippedDown.ReplaceAllString(document.text, "")
	return !saysAdopted(withoutSubsetWord) && !copies.linksOwnRepository(firstBytes(document.text, headerBytes))
}

// isVendoredTitle needs the library that a title names to be the one that the folder is named after: "Vendored Libraries"
// lists what other folders hold.
func (copies *Judge) isVendoredTitle(folder, title string) bool {
	match := vendoredTitle.FindStringSubmatch(title)
	library := path.Base(folder)
	return match != nil && copies.namesLibrary(library) && slices.ContainsFunc(strings.Fields(match[1]+match[2]), func(word string) bool {
		return productName(path.Base(word)) == productName(library)
	})
}

func (copies *Judge) linksOwnRepository(text string) bool {
	return slices.ContainsFunc(hostedSource.FindAllStringSubmatch(text, -1), func(match []string) bool {
		return copies.identity().owns(strings.ToLower(match[1]))
	})
}

// readmeTitle returns the first line of a readme that says something, or the first heading of a page.
func readmeTitle(name, text string) string {
	if isPage(name) {
		if heading := pageHeading.FindStringSubmatch(text); heading != nil {
			return strings.TrimSpace(markupTag.ReplaceAllString(heading[1], ""))
		}
		return ""
	}
	for line := range strings.Lines(text) {
		if title := strings.Trim(line, "#=*/`_ \t\n\ufeff"); title != "" && !aboveTitle.MatchString(line) {
			return title
		}
	}
	return ""
}

// namesOutsideLibrary recognises "Quay Grid for editors" above a link to github.com/adamoss/quay-grid. A link to
// quaygrid.example alone does not tell who wrote the folder, so then a licence or a file has to name the author.
func (copies *Judge) namesOutsideLibrary(folder string, document originDocument, holders []string) bool {
	names := func(linked string) bool { return copies.isTitledAfter(document, linked) }
	if slices.ContainsFunc(hostedSource.FindAllStringSubmatch(document.text, -1), func(match []string) bool {
		return names(strings.TrimSuffix(match[2], ".git")) && !copies.identity().owns(strings.ToLower(match[1]))
	}) {
		return true
	}
	return slices.ContainsFunc(homepageHost.FindAllStringSubmatch(document.text, -1), func(match []string) bool {
		return names(match[1]) && (len(holders) > 0 || copies.hasFileOf(folder, match[1]))
	})
}

// isTitledAfter tells whether the first words of a readme's title spell the name of an outside library.
func (copies *Judge) isTitledAfter(document originDocument, library string) bool {
	name, words := productName(library), ""
	titleWords := strings.Fields(document.title)
	return len(name) >= minTitleName && copies.namesLibrary(library) && slices.ContainsFunc(titleWords[:min(len(titleWords), maxTitleWords)], func(word string) bool {
		words += word
		return productName(words) == name
	})
}

// readmeAuthors returns whom a readme names that holds the terms of the licence itself: its title names the linked
// repository, and its copyright the owner of that repository.
func (copies *Judge) readmeAuthors(documents []originDocument) []string {
	for _, document := range documents {
		if !licenseTerms.MatchString(document.text) {
			continue
		}
		holders := copyrightHolders(document.text)
		links := append(hostedSource.FindAllStringSubmatch(document.text, -1), projectPages.FindAllStringSubmatch(document.text, -1)...)
		for _, link := range links {
			if !copies.isTitledAfter(document, strings.TrimSuffix(link[2], ".git")) || copies.identity().owns(strings.ToLower(link[1])) {
				continue
			}
			index := slices.IndexFunc(holders, func(holder string) bool {
				return productName(holder) == productName(link[1]) && !copies.identity().owns(holder)
			})
			if index >= 0 {
				return holders[index : index+1]
			}
		}
	}
	return nil
}

// hasFileOf looks for a header with an author, a licence and the home page of the library as that of the file's project.
func (copies *Judge) hasFileOf(folder, home string) bool {
	below := copies.filesBelow(folder)
	return slices.ContainsFunc(below[:min(len(below), maxUnitFiles)], func(file string) bool {
		if !isPlainScript(file) {
			return false
		}
		header := attributionHeader(copies.text(file))
		stated := homeLine.FindStringSubmatch(header)
		return stated != nil && strings.EqualFold(stated[1], home) && authorLine.MatchString(header) && licenseWord.MatchString(header)
	})
}

// folderLicense returns whom the licence in a folder names, and whether there is one.
func (copies *Judge) folderLicense(folder string) (holders []string, found bool) {
	files := copies.filesIn(folder)
	for _, name := range rootLicenses {
		if slices.Contains(files, name) {
			return licenseHolders(copies.text(folder + "/" + name)), true
		}
	}
	return nil, false
}

// mainNamesHolder recognises editor/ with a licence and an editor.js by the same author. The pages and languages beside
// them carry no notice.
func (copies *Judge) mainNamesHolder(folder string, files, holders []string) bool {
	library := path.Base(folder)
	if !copies.namesLibrary(library) {
		return false
	}
	return slices.ContainsFunc(files, func(name string) bool {
		if !isPlainScript(name) || !strings.EqualFold(strings.TrimSuffix(name, path.Ext(name)), library) {
			return false
		}
		return slices.ContainsFunc(holderNames(attributionHeader(copies.text(folder+"/"+name))), func(holder string) bool { return slices.Contains(holders, holder) })
	})
}
