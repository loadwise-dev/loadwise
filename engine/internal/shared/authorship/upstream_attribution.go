package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const maxAttributionBytes = 3072

func firstBytes(text string, length int) string {
	return text[:min(len(text), length)]
}

var (
	hostedSource   = regexp.MustCompile(`(?i)(?:github\.com|gitlab\.com|bitbucket\.org)[/:]([\w.-]+)/([\w.-]+)`)
	homepageHost   = regexp.MustCompile(`(?i)https?://(?:www\.)?([\w-]+)\.[a-z]{2,}`)
	releaseNumber  = regexp.MustCompile(`(?i)\bv?\d+\.\d+\.\d+|\bv\d+\.\d+|@?version:?\s+v?\d`)
	releaseTitle   = regexp.MustCompile(`(?im)^[\s/*!#]*(?:@\w+\s+)?((?:[\w.$-]+ ){0,4}?[\w.$-]+?)\s*[,:–—-]*\s*\(?(?:version|ver\.?)?[ :]*v?\d+\.\d+`)
	copyrightedBy  = regexp.MustCompile(`(?im)^[\s/*!#]*([\w.$ -]{2,40}?)\s*,\s*copyright\b`)
	describedTitle = regexp.MustCompile(`^([\w.$ -]{2,40}?)(?:\s+(?:-+|–|—|\|)\s|:\s|,\s)`)
	licencePage    = regexp.MustCompile(`(?i)https?://\S*(?:licen[cs]e|copying|apache\.org|opensource\.org|gnu\.org)\S*`)
	// The last part of a project's address.
	projectPage   = regexp.MustCompile(`https?://[\w.-]+/(?:[\w.~-]+/)*?([\w.-]+)/?(?:[\s)>]|$)`)
	pluginTitle   = regexp.MustCompile(`(?i)^[\s/*!#]*([\w.$-]+)\s+(?:plug-?in|extension|add-?on)\b`)
	licenseWord   = regexp.MustCompile(`(?i)\blicen[cs]ed?\b|\bMIT\b|\bBSD\b|\bcopyright\b`)
	apacheVersion = regexp.MustCompile(`(?i)licen[cs]e,?\s+version\s+\d(?:\.\d)?`)
	// A header that says where the code was copied from, not merely where an idea came from.
	copiedFrom = regexp.MustCompile(`(?i)\b(?:taken|copied|vendored)\s+(?:verbatim\s+|directly\s+)?from\s+(?:the\s+)?<?https?://`)
	// A licence granted by a named author is a notice even without the word copyright.
	licensedAuthor = regexp.MustCompile(`\bby[ \t]+(\p{Lu}[\w.]+(?:[ \t]+\p{Lu}[\w.]+)?)[ \t]+under[ \t]+(?:the[ \t]+)?(?:MIT|BSD|Apache|GPL|LGPL)\b`)
	// "Released under the MIT license by Ada Moss" names the author last.
	licenceGiver = regexp.MustCompile(`(?:MIT|BSD|Apache|GPL|LGPL)[ \t]+licen[cs]e[ \t]+by[ \t]+(\p{Lu}[\w.]+(?:[ \t]+\p{Lu}[\w.]+)?)`)
	// Every unmodified copy of these licences speaks of derived products or portions.
	licenseClause = regexp.MustCompile(`(?i)products[\s*/]+derived[\s*/]+from[\s*/]+this[\s*/]+software|substantial[\s*/]+portions[\s*/]+of`)
	// The GPL notice ends with the address of its terms.
	licenseAddress = regexp.MustCompile(`(?i)\bif\s+not,[\s*/#]+see[\s*/#]+<?https?://www\.gnu\.org/licenses`)
	// "For details, see .../LICENCE.txt" points at the terms, not at a work that the code follows. Only a licence file
	// counts: an application's GPL notice sends its reader to gnu.org/licenses/ above its own code.
	termsPointer = regexp.MustCompile(`(?i)\bsee\b([^\n]{0,20}?https?://[^\s)>]*/(?:licen[cs]e|copying)\.(?:txt|md|html?)(?:[\s)>]|\.?$))`)
	// "See .../graphs/contributors for the full list of contributors" lists a library's authors; it cites no source that
	// the code follows.
	contributorsPointer = regexp.MustCompile(`(?i)\bsee\b([^\n]{0,20}?https?://(?:www\.)?(?:github|gitlab)\.com/[\w.-]+/[\w.-]+/(?:-/)?(?:graphs/)?contributors\b)`)
	// "See <address> for more info." right after the licence points at the home page of the work. Elsewhere it can cite an
	// article that the code follows.
	furtherReading = regexp.MustCompile(`(?i)\b(licen[cs]e)\.?[ \t]*(?:\r?\n[ \t*/#]*)?see\b[^\n]{0,20}?https?://[^\s)>]+[\s*/#]+for[\s*/#]+(?:more|further)[\s*/#]+(?:info(?:rmation)?|details)\b`)
	// "Keyboard is a small shortcut library for ..." names the library that the file holds. "A helper around the jQuery library"
	// names another one.
	selfDescribedLibrary = regexp.MustCompile(`(?m)^[\s/*!#]*([\w.-]+) is an? ([^\n]{0,60})\blibrary\b`)
	namesAnotherWork     = regexp.MustCompile(`(?i)\b(?:for|around|of|on|to|from|with|using|in|by|that|which|over|above|the)\b`)
	localWork            = regexp.MustCompile(`(?i)\b(?:adapt(?:ed|ation)|modified\b|our\s+(?:own\s+)?(?:fixes|changes)\b|edit\s+(?:[\w']+\s+){0,3}?(?:here|directly|freely)\b|modifications?\s+(?:by|copyright|made)|(?:is|are|was)\s+modified|based\s+(?:up)?on|derived\s+from|portions?\s+of|inspir\w+|customi[sz]ed|rewrote|rewritten|reworked|ported\s+(?:from|to)|drop-in|replacement\s+for|contains\s+code|follows\b|credits?\b|references?\b|see\b[^\n]{0,20}https?:|similar\s+to)`)
	// The same words about a file that nobody changed, a date, or what a licence permits.
	untouchedWork = regexp.MustCompile(`(?i)\b(?:(?:not|never|last|date|be|or)[\s*/:-]+(?:been\s+)?modified|(?:not|don['’]t|never)\s+(?:\w+\s+)?edit)\b`)
	// What a library says about its own history, which does not make the copy a local work.
	lineage = regexp.MustCompile(`(?i)\b(?:based\s+(?:up)?on|inspir\w+|portions?\s+of|contains\s+code|drop-in|replacement\s+for|follows\b|credits?\b|references?\b|see\b[^\n]{0,20}https?:|similar\s+to)`)
	// The licence notice of an application names its contributors in the same way.
	programNotice = regexp.MustCompile(`(?i)\bfree\s+software\b`)
	// A revision control keyword keeps the name that the file had in its author's repository.
	revisionName = regexp.MustCompile(`\$Id:?\s+([\w.-]+?)(?:,v)?\s`)
	// foo-1.2.3.js, foo@2.0/ and dated snapshots name the release they hold.
	releaseName = regexp.MustCompile(`(?i)[a-z][\w.]*[-_@.]v?\d+\.\d+|[a-z][\w.]*[-_]\d{4}-\d\d-\d\d`)
	vendorPath  = regexp.MustCompile(`(?i)(?:^|/)[_.]*(?:vendors?|vendored|third[-_]?party|3(?:rd[-_]?)?party|externals?|bower_components)/`)
	// Weaker than a vendor folder: only used together with a separate licence.
	libraryPath = regexp.MustCompile(`(?i)(?:^|/)[_.]*(?:vendors?|vendored|third[-_]?party|3(?:rd[-_]?)?party|externals?|libs?|public|static|assets|javascripts)/`)
	// Where a site keeps the scripts it serves or did not write. The lib folder of a Node project holds its own sources.
	servedLibrary = regexp.MustCompile(`(?i)(?:^|/)(?:libs|public|static|javascripts|webapp|(?:src|js|javascripts?|app|web|www|client|frontend|scripts)/(?:[^/]+/)*lib)/`)
	// The part of those folders that does not hold a site's own scripts too.
	scriptLibrary = regexp.MustCompile(`(?i)(?:^|/)(?:libs|(?:src|js|javascripts?|app|web|www|client|frontend|scripts)/(?:[^/]+/)*lib)/`)
	nameSuffix    = regexp.MustCompile(`(?i)[-_.@]v?\d+\.\d.*$|\.[cm]?[jt]sx?$|[.-](?:js|min|all|umd|bundle|dist)$`)
)

// Names too common to identify a library.
var commonFileNames = wordSet("index main lib libs src core util utils js common app base static public vendor assets dist build types " +
	"type data client server web components component helpers helper license https www github com plugins plugin modules module " +
	"scripts script test tests theme config constants error errors path paths api html node react vue opensource gnu apache mozilla " +
	"creativecommons stackoverflow npmjs developer gist wikipedia google microsoft facebook")

func productName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	for range 3 {
		name = nameSuffix.ReplaceAllString(name, "")
	}
	name = strings.TrimPrefix(strings.TrimPrefix(name, "jquery."), "jquery-")
	return strings.TrimSuffix(notAlphanumer.ReplaceAllString(name, ""), "js")
}

func repositoryName(name string) string {
	return productName(strings.TrimSuffix(name, ".git"))
}

// attributionHeader returns the comments at the start of a line near the top
// of the file. Shims and imports can precede a library's own banner.
func attributionHeader(text string) string {
	return strings.Join(headerComments(text), "\n")
}

func headerComments(text string) []string {
	header := firstBytes(text, maxAttributionBytes)
	if !strings.Contains(header, "/*") && !strings.Contains(header, "//") {
		return nil
	}
	return lineStartComments(strings.TrimLeft(strings.ReplaceAll(header, "\r\n", "\n"), " \t\n\ufeff"))
}

var pageComment = regexp.MustCompile(`(?s)<!--.*?(?:-->|$)`)

// fileComments returns the header comments in the notation of file's language.
func fileComments(file, text string) []string {
	switch strings.ToLower(path.Ext(file)) {
	case ".html", ".htm", ".vue", ".svelte", ".astro":
		return pageComment.FindAllString(firstBytes(text, maxAttributionBytes), -1)
	case ".py", ".rb", ".sh", ".pl":
		return hashComments(firstBytes(text, maxAttributionBytes))
	}
	if !slices.Contains(scriptExtensions, strings.ToLower(path.Ext(file))) {
		return openingComments(text)
	}
	return headerComments(text)
}

// openingComments stops at the first line of code: below it, the comments of a Go or Java file describe declarations.
func openingComments(text string) []string {
	comments := []string{}
	for rest := strings.TrimSpace(withoutOpeningTag(firstBytes(text, maxAttributionBytes))); ; {
		found := []string{}
		if strings.HasPrefix(rest, "/*") || strings.HasPrefix(rest, "//") {
			found = headerComments(rest)
		}
		if len(found) == 0 {
			return comments
		}
		comments = append(comments, found[0])
		rest = strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(rest, "\r\n", "\n"), found[0]))
	}
}

// withoutOpeningTag drops the tag that every PHP file begins with.
func withoutOpeningTag(text string) string {
	return strings.TrimPrefix(strings.TrimPrefix(text, "\ufeff"), "<?php")
}

func hashComments(header string) []string {
	comments, run := []string{}, ""
	for line := range strings.Lines(strings.ReplaceAll(header, "\r\n", "\n")) {
		if strings.HasPrefix(line, "#") {
			run += line
			continue
		}
		if run != "" {
			comments, run = append(comments, run), ""
		}
	}
	if run != "" {
		comments = append(comments, run)
	}
	return comments
}

// lineStartComments returns each block comment, and each run of line comments,
// that begins a line. It also includes indented banner comments (such as inside
// an IIFE wrapper) that carry @preserve, @license, @copyright, or /*!.
func lineStartComments(header string) []string {
	comments := []string{}
	for rest := header; rest != ""; {
		if candidate, advance, ok := indentedBannerPrefix(rest); ok {
			comments = append(comments, candidate)
			rest = rest[advance:]
			continue
		}
		length := 0
		if strings.HasPrefix(rest, "/*") {
			length = blockCommentLength(rest)
		}
		for strings.HasPrefix(rest[length:], "//") && (length == 0 || rest[length-1] == '\n') {
			length += lineLength(rest[length:])
		}
		if length > 0 {
			comments = append(comments, rest[:length])
		}
		if length == 0 || rest[length-1] != '\n' {
			length += lineLength(rest[length:])
		}
		rest = rest[length:]
	}
	return comments
}

func indentedBannerPrefix(rest string) (string, int, bool) {
	trimmed := strings.TrimLeft(rest, " \t")
	if len(trimmed) == len(rest) || !strings.HasPrefix(trimmed, "/*") {
		return "", 0, false
	}
	candidate := trimmed[:blockCommentLength(trimmed)]
	if !isIndentedBanner(candidate) {
		return "", 0, false
	}
	length := len(rest) - len(trimmed) + len(candidate)
	if length == 0 || rest[length-1] != '\n' {
		length += lineLength(rest[length:])
	}
	return candidate, length, true
}

func blockCommentLength(text string) int {
	if closing := strings.Index(text[2:], "*/"); closing >= 0 {
		return closing + 4
	}
	return len(text)
}

func isIndentedBanner(comment string) bool {
	if strings.HasPrefix(comment, "/*!") {
		return true
	}
	lower := strings.ToLower(comment)
	return strings.Contains(lower, "@preserve") || strings.Contains(lower, "@license") || strings.Contains(lower, "@copyright")
}

func lineLength(text string) int {
	if end := strings.IndexByte(text, '\n'); end >= 0 {
		return end + 1
	}
	return len(text)
}

// isLocalWork tells whether a text says that somebody changed the code after copying it.
func isLocalWork(text string) bool {
	if strings.Contains(text, "://") {
		text = contributorsPointer.ReplaceAllString(termsPointer.ReplaceAllString(text, "$1"), "$1")
		text = furtherReading.ReplaceAllString(text, "$1")
	}
	return localWork.MatchString(text) && localWork.MatchString(untouchedWork.ReplaceAllString(text, ""))
}

// saysCopied joins the header's comments: the notice and the source address are often written apart. A project's
// licence can name the holder of code it includes, so only the holder of most headers counts as this project.
func (copies *Judge) saysCopied(comments []string) bool {
	header := strings.Join(comments, "\n")
	// Text searches cost far less than the pattern, which most headers cannot match.
	if !strings.Contains(header, "://") || !containsAny(strings.ToLower(header), copyVerbs) || !copiedFrom.MatchString(header) || isLocalWork(licenseClause.ReplaceAllString(header, "")) {
		return false
	}
	identity := copies.identity()
	for _, match := range hostedSource.FindAllStringSubmatch(header, -1) {
		if identity.names[repositoryName(match[2])] {
			return false
		}
	}
	holders := holderNames(header)
	for _, holder := range holders {
		if identity.isHouse(identity.census[holder]) {
			return false
		}
	}
	return len(holders) > 0
}

var copyVerbs = []string{"taken", "copied", "vendored", "lifted"}

func containsAny(text string, words []string) bool {
	return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(text, word) })
}

// isUpstream needs two independent signals: an attribution to somebody else,
// and a location or release that identifies the attributed library. A licence
// header alone is on every file of many projects.
func (copies *Judge) isUpstream(file, text string) bool {
	// TypeScript under a library folder is often a workspace of this project; under a vendor folder it is not.
	if (isPlainScript(file) || vendorPath.MatchString(file)) && copies.inLicensedFolder(file) {
		return true
	}
	comments := fileComments(file, text)
	if copies.saysCopied(comments) || copies.pointsAtForeignRoot(file, comments) {
		return true
	}
	for _, comment := range comments {
		if copies.namesUpstream(file, comment) {
			return true
		}
	}
	return false
}

// attribution is what a comment says about the origin of its file.
type attribution struct {
	comment string
	foreign bool
	release bool
	holders []string
	// Only the notice of the GPL sounds like local work. Contributors to an application put it above their files too.
	program bool
	// A licensed release or project page without a named holder.
	anonymous    bool
	repositories map[string]bool
}

// attribution returns nil for a comment that names nobody else. Projects repeat
// one header in thousands of files, so each distinct comment is read once.
func (copies *Judge) attribution(comment string) *attribution {
	known, checked := copies.attributions[comment]
	if !checked {
		known = copies.readAttribution(comment)
		copies.attributions[comment] = known
	}
	return known
}

func (copies *Judge) readAttribution(comment string) *attribution {
	namesHomepage := titledAfterHomepage(comment)
	if !licenseWord.MatchString(comment) && !hostedSource.MatchString(comment) && !namesHomepage {
		return nil
	}
	comment = licenseClause.ReplaceAllString(comment, "")
	release := releaseNumber.MatchString(apacheVersion.ReplaceAllString(comment, ""))
	program := false
	if isLocalWork(comment) && !(release && isBanner(comment) && !isLocalWork(lineage.ReplaceAllString(comment, ""))) {
		if comment = licenseAddress.ReplaceAllString(comment, ""); isLocalWork(comment) {
			return nil
		}
		program = true
	}
	identity := copies.identity()
	// One company releases several projects, and a copy of another one is still a copy.
	sibling := release && isBanner(comment) && copies.namesSiblingRepository(comment)
	// A banner titled after this project is its own, whoever holds the rights.
	if !sibling && identity.ownsWord(strings.ToLower(commentTitle(comment))) {
		return nil
	}
	if !sibling && namesHomepage {
		if title := releaseTitle.FindStringSubmatch(comment); title != nil && identity.ownsWord(productName(title[1])) {
			return nil
		}
	}
	read := &attribution{comment: comment, release: release, program: program, repositories: make(map[string]bool)}
	holders := holderNames(comment)
	for _, pattern := range []*regexp.Regexp{licensedAuthor, licenceGiver} {
		for _, author := range pattern.FindAllStringSubmatch(comment, -1) {
			holders = append(holders, strings.ToLower(author[1]))
		}
	}
	read.holders = holders
	for _, holder := range holders {
		// In a repository of this owner, somebody else's notice marks a fork that the owner maintains.
		if identity.owns(holder) != sibling {
			return nil
		}
		read.foreign = true
	}
	for _, match := range hostedSource.FindAllStringSubmatch(comment, -1) {
		if identity.names[productName(match[1])] && !sibling || identity.names[repositoryName(match[2])] {
			return nil
		}
		read.repositories[repositoryName(match[2])] = true
	}
	if !read.foreign && len(read.repositories) == 0 {
		read.anonymous = namesHomepage || licenseWord.MatchString(comment) && (release || projectPage.MatchString(licencePage.ReplaceAllString(comment, "")))
		if !read.anonymous {
			return nil
		}
	}
	return read
}

// titledAfterHomepage recognises "PrismJS 1.29.0" above https://prismjs.com, a release banner without a licence.
func titledAfterHomepage(comment string) bool {
	if !strings.Contains(comment, "://") {
		return false
	}
	title, home := releaseTitle.FindStringSubmatch(comment), homepageHost.FindStringSubmatch(comment)
	if title == nil {
		return false
	}
	name := productName(title[1])
	if len(name) <= 2 || commonFileNames[name] {
		return false
	}
	if home != nil && name == productName(home[1]) {
		return true
	}
	if !isBanner(comment) {
		return false
	}
	page := projectPage.FindStringSubmatch(licencePage.ReplaceAllString(comment, ""))
	return page != nil && name == productName(page[1])
}

// isBanner tells whether a comment is one that build tools keep in a distributed file.
func isBanner(comment string) bool {
	return strings.HasPrefix(comment, "/*!") || strings.Contains(comment, "@license") || strings.Contains(comment, "@preserve")
}

func (copies *Judge) namesSiblingRepository(comment string) bool {
	identity := copies.identity()
	found := false
	for _, match := range hostedSource.FindAllStringSubmatch(comment, -1) {
		if identity.names[repositoryName(match[2])] || identity.ownsWord(match[2]) {
			return false
		}
		found = found || identity.names[productName(match[1])]
	}
	return found
}

func (copies *Judge) namesUpstream(file, header string) bool {
	origin := copies.attribution(header)
	if origin == nil {
		return false
	}
	if !isScript(file) && !isPage(file) && copies.isHouseOutside(libraryUnit(file), strings.ToLower(path.Ext(file)), origin.holders) {
		return false
	}
	// PHP applications keep the versions of their own API in such folders.
	if releaseName.MatchString(file) && !origin.program && path.Ext(file) != ".php" {
		return true
	}
	comment, release := origin.comment, origin.release
	names := copies.locationNames(file)
	isHomeRelease := origin.foreign && release && libraryPath.MatchString(file) && matchesAny(names, libraryHomes(origin))
	if origin.program {
		return isHomeRelease
	}
	if matchesAny(names, origin.repositories) && (isPlainScript(file) || release) {
		return release && licenseWord.MatchString(comment) || slices.Contains(scriptExtensions, path.Ext(file)) && (release || licenseWord.MatchString(comment))
	}
	published := matchesAny(names, publishedNames(comment))
	if origin.anonymous {
		return isPlainScript(file) && (published || vendorPath.MatchString(file) || release && isBanner(comment) && servedLibrary.MatchString(file))
	}
	if !origin.foreign {
		return licenseWord.MatchString(comment) && namesOriginalFile(file, comment)
	}
	if vendorPath.MatchString(file) || keepsRevisionName(file, comment) || extendsPageName(file, comment) {
		return true
	}
	if !isPlainScript(file) {
		// A site often starts its own page from another project's example, which keeps the notice.
		return isPage(file) && (published || scriptLibrary.MatchString(file)) || isHomeRelease
	}
	if release && isBanner(comment) || published || strings.HasPrefix(path.Base(file), "jquery.") {
		return true
	}
	return servedLibrary.MatchString(file) && !programNotice.MatchString(comment)
}

// Shorter names are words that unrelated files start with.
const minPageName = 6

// extendsPageName recognises tilecutter_v2.py with a notice that links to /projects/tilecutter/.
func extendsPageName(file, comment string) bool {
	name := productName(path.Base(file))
	return slices.ContainsFunc(projectPage.FindAllStringSubmatch(comment, -1), func(match []string) bool {
		// A link to one source file names the origin of a port that this project maintains.
		if path.Ext(match[1]) != "" {
			return false
		}
		page := productName(match[1])
		return len(page) >= minPageName && !commonFileNames[page] && strings.HasPrefix(name, page)
	})
}

func keepsRevisionName(file, comment string) bool {
	match := revisionName.FindStringSubmatch(comment)
	return match != nil && path.Ext(match[1]) == path.Ext(file) &&
		strings.HasPrefix(path.Base(file), strings.TrimSuffix(match[1], path.Ext(match[1])))
}

// A TypeScript copy can keep the name of the JavaScript file it came from.
func namesOriginalFile(file, comment string) bool {
	stem := strings.TrimSuffix(path.Base(file), path.Ext(file))
	first := strings.TrimLeft(comment, "/*! \t\r\n")
	return strings.HasPrefix(first, stem+".js\n") || strings.HasPrefix(first, stem+".js ")
}

func publishedNames(comment string) map[string]bool {
	names := make(map[string]bool)
	for _, pattern := range []*regexp.Regexp{homepageHost, releaseTitle, copyrightedBy, pluginTitle, projectPage} {
		for _, match := range pattern.FindAllStringSubmatch(comment, -1) {
			names[productName(match[1])] = true
		}
	}
	for _, match := range selfDescribedLibrary.FindAllStringSubmatch(comment, -1) {
		if !namesAnotherWork.MatchString(match[2]) {
			names[productName(match[1])] = true
		}
	}
	title := strings.TrimRight(commentTitle(comment), " .\r")
	names[productName(title)] = true
	// "canvg.js - Javascript SVG parser"
	if name := describedTitle.FindStringSubmatch(title); name != nil {
		names[productName(name[1])] = true
	}
	return names
}

// libraryHomes are the names of the sites that a notice links, such as pchart for http://pchart.example. A site named
// after the holder of the rights is that of a company, which can be the team itself.
func libraryHomes(origin *attribution) map[string]bool {
	names := make(map[string]bool)
	for _, match := range homepageHost.FindAllStringSubmatch(origin.comment, -1) {
		name := productName(match[1])
		if !slices.ContainsFunc(origin.holders, func(holder string) bool { return strings.Contains(productName(holder), name) }) {
			names[name] = true
		}
	}
	return names
}

var bannerTagPrefix = regexp.MustCompile(`(?i)^@(?:preserve|licen[cs]e|copyright)\s+`)

func commentTitle(comment string) string {
	title, _, _ := strings.Cut(strings.TrimLeft(comment, "<-#/*! \t\r\n"), "\n")
	return bannerTagPrefix.ReplaceAllString(title, "")
}

// locationNames are the file name and its two closest folders, without names
// that say nothing about a library or that belong to this project.
func (copies *Judge) locationNames(file string) []string {
	segments := strings.Split(file, "/")
	names := []string{}
	for _, segment := range segments[max(0, len(segments)-3):] {
		name := productName(segment)
		if len(name) > 2 && !commonFileNames[name] && !copies.identity().names[name] {
			names = append(names, name)
		}
	}
	return names
}

func matchesAny(names []string, known map[string]bool) bool {
	for _, name := range names {
		if known[name] {
			return true
		}
	}
	return false
}

// A library folder that keeps its author's licence next to the code is a copy
// as a whole. Workspace packages also carry licences, so the folder must sit
// where a site keeps third-party scripts.
func (copies *Judge) inLicensedFolder(file string) bool {
	for folder := path.Dir(file); folder != "." && folder != "/"; folder = path.Dir(folder) {
		if !libraryPath.MatchString(path.Dir(folder) + "/") {
			return false
		}
		if copies.hasForeignLicense(folder, vendorPath.MatchString(folder+"/")) {
			return true
		}
	}
	return false
}

// In a vendor folder a licence that names nobody, such as the text of the Apache licence, still marks the library.
func (copies *Judge) hasForeignLicense(folder string, vendored bool) bool {
	// The identity can already settle a folder.
	copies.identity()
	if foreign, checked := copies.licensed[folder]; checked {
		return foreign
	}
	foreign := false
	for _, name := range rootLicenses {
		if !copies.files.FileExists(copies.root + "/" + folder + "/" + name) {
			continue
		}
		holders := licenseHolders(copies.text(folder + "/" + name))
		foreign = vendored || len(holders) > 0
		for _, holder := range holders {
			foreign = foreign && !copies.identity().owns(holder)
		}
		break
	}
	copies.licensed[folder] = foreign
	return foreign
}
