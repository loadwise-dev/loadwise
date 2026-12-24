package authorship

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

const maxAttributionBytes = 3072

func firstBytes(text string, length int) string {
	return text[:min(len(text), length)]
}

var (
	hostedSource  = regexp.MustCompile(`(?i)(?:github\.com|gitlab\.com|bitbucket\.org)[/:]([\w.-]+)/([\w.-]+)`)
	homepageHost  = regexp.MustCompile(`(?i)https?://(?:www\.)?([\w-]+)\.[a-z]{2,}`)
	releaseNumber = regexp.MustCompile(`(?i)\bv?\d+\.\d+\.\d+|\bv\d+\.\d+|@?version:?\s+v?\d`)
	releaseTitle  = regexp.MustCompile(`(?im)^[\s/*!#]*(?:@\w+\s+)?((?:[\w.$-]+ ){0,4}?[\w.$-]+?)\s*[,:–—-]*\s*\(?(?:version|ver\.?)?[ :]*v?\d+\.\d+`)
	copyrightedBy = regexp.MustCompile(`(?im)^[\s/*!#]*([\w.$ -]{2,40}?)\s*,\s*copyright\b`)
	pluginTitle   = regexp.MustCompile(`(?i)^[\s/*!#]*([\w.$-]+)\s+(?:plug-?in|extension|add-?on)\b`)
	licenseWord   = regexp.MustCompile(`(?i)\blicen[cs]ed?\b|\bMIT\b|\bBSD\b|\bcopyright\b`)
	apacheVersion = regexp.MustCompile(`(?i)licen[cs]e,?\s+version\s+\d(?:\.\d)?`)
	// A header that says where the code was copied from, not merely where an idea came from.
	copiedFrom = regexp.MustCompile(`(?i)\b(?:taken|copied|vendored)\s+(?:verbatim\s+|directly\s+)?from\s+(?:the\s+)?<?https?://`)
	// A licence granted by a named author is a notice even without the word copyright.
	licensedAuthor = regexp.MustCompile(`\bby[ \t]+(\p{Lu}[\w.]+(?:[ \t]+\p{Lu}[\w.]+)?)[ \t]+under[ \t]+(?:the[ \t]+)?(?:MIT|BSD|Apache|GPL|LGPL)\b`)
	// Every unmodified copy of these licences speaks of derived products or portions.
	licenseClause = regexp.MustCompile(`(?i)derived\s+from[\s*/]+this\s+software|substantial[\s*/]+portions[\s*/]+of`)
	localWork     = regexp.MustCompile(`(?i)\b(?:adapt(?:ed|ation)|modified\s+(?:from|by|for|to|version)|modifications?\s+(?:by|copyright|made)|(?:is|are|was)\s+modified|based\s+(?:up)?on|derived\s+from|portions?\s+of|inspir\w+|customi[sz]ed|rewritten|reworked|ported\s+(?:from|to)|drop-in|replacement\s+for|contains\s+code|follows\b|credits?\b|references?\b|see\b[^\n]{0,20}https?:|similar\s+to)`)
	// foo-1.2.3.js, foo@2.0/ and dated snapshots name the release they hold.
	releaseName = regexp.MustCompile(`(?i)[a-z][\w.]*[-_@.]v?\d+\.\d+|[a-z][\w.]*[-_]\d{4}-\d\d-\d\d`)
	vendorPath  = regexp.MustCompile(`(?i)(?:^|/)(?:vendors?|vendored|third[-_]?party|3rd[-_]?party|externals?|bower_components)/`)
	// Weaker than a vendor folder: only used together with a separate licence.
	libraryPath = regexp.MustCompile(`(?i)(?:^|/)(?:vendors?|vendored|third[-_]?party|3rd[-_]?party|externals?|libs?|public|static|assets|javascripts)/`)
	nameSuffix  = regexp.MustCompile(`(?i)[-_.@]v?\d+\.\d.*$|\.[cm]?[jt]sx?$|[.-](?:js|min|all|umd|bundle|dist)$`)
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
	return lineStartComments(strings.ReplaceAll(header, "\r\n", "\n"))
}

// lineStartComments returns each block comment, and each run of line comments,
// that begins a line. The last one can be cut off.
func lineStartComments(header string) []string {
	comments := []string{}
	for rest := header; rest != ""; {
		length := 0
		if strings.HasPrefix(rest, "/*") {
			length = len(rest)
			if closing := strings.Index(rest[2:], "*/"); closing >= 0 {
				length = closing + 4
			}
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

func lineLength(text string) int {
	if end := strings.IndexByte(text, '\n'); end >= 0 {
		return end + 1
	}
	return len(text)
}

// saysCopied joins the header's comments: the notice and the source address are often written apart. A project's
// licence can name the holder of code it includes, so only the holder of most headers counts as this project.
func (copies *Judge) saysCopied(comments []string) bool {
	header := strings.Join(comments, "\n")
	// Text searches cost far less than the pattern, which most headers cannot match.
	if !strings.Contains(header, "://") || !containsAny(strings.ToLower(header), copyVerbs) || !copiedFrom.MatchString(header) || localWork.MatchString(licenseClause.ReplaceAllString(header, "")) {
		return false
	}
	identity := copies.identity()
	for _, match := range hostedSource.FindAllStringSubmatch(header, -1) {
		if identity.names[productName(match[2])] {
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
	comments := headerComments(text)
	if copies.saysCopied(comments) {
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
	comment      string
	foreign      bool
	release      bool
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
	if !licenseWord.MatchString(comment) && !hostedSource.MatchString(comment) {
		return nil
	}
	comment = licenseClause.ReplaceAllString(comment, "")
	if localWork.MatchString(comment) {
		return nil
	}
	identity := copies.identity()
	// A banner titled after this project is its own, whoever holds the rights.
	if identity.ownsWord(strings.ToLower(commentTitle(comment))) {
		return nil
	}
	read := &attribution{comment: comment, repositories: make(map[string]bool)}
	holders := holderNames(comment)
	for _, author := range licensedAuthor.FindAllStringSubmatch(comment, -1) {
		holders = append(holders, strings.ToLower(author[1]))
	}
	for _, holder := range holders {
		if identity.owns(holder) {
			return nil
		}
		read.foreign = true
	}
	for _, match := range hostedSource.FindAllStringSubmatch(comment, -1) {
		if identity.names[productName(match[1])] || identity.names[productName(match[2])] {
			return nil
		}
		read.repositories[productName(match[2])] = true
	}
	if !read.foreign && len(read.repositories) == 0 {
		return nil
	}
	read.release = releaseNumber.MatchString(apacheVersion.ReplaceAllString(comment, ""))
	return read
}

func (copies *Judge) namesUpstream(file, header string) bool {
	origin := copies.attribution(header)
	if origin == nil {
		return false
	}
	if releaseName.MatchString(file) {
		return true
	}
	comment, release := origin.comment, origin.release
	names := copies.locationNames(file)
	if matchesAny(names, origin.repositories) && (isPlainScript(file) || release) {
		return release || licenseWord.MatchString(comment)
	}
	if !origin.foreign {
		return licenseWord.MatchString(comment) && namesOriginalFile(file, comment)
	}
	if vendorPath.MatchString(file) {
		return true
	}
	if !isPlainScript(file) {
		return false
	}
	if release && (strings.HasPrefix(comment, "/*!") || strings.Contains(comment, "@license") || strings.Contains(comment, "@preserve")) {
		return true
	}
	return matchesAny(names, publishedNames(comment))
}

// A TypeScript copy can keep the name of the JavaScript file it came from.
func namesOriginalFile(file, comment string) bool {
	stem := strings.TrimSuffix(path.Base(file), path.Ext(file))
	first := strings.TrimLeft(comment, "/*! \t\r\n")
	return strings.HasPrefix(first, stem+".js\n") || strings.HasPrefix(first, stem+".js ")
}

func publishedNames(comment string) map[string]bool {
	names := make(map[string]bool)
	for _, pattern := range []*regexp.Regexp{homepageHost, releaseTitle, copyrightedBy, pluginTitle} {
		for _, match := range pattern.FindAllStringSubmatch(comment, -1) {
			names[productName(match[1])] = true
		}
	}
	names[productName(commentTitle(comment))] = true
	return names
}

func commentTitle(comment string) string {
	title, _, _ := strings.Cut(strings.TrimLeft(comment, "/*! \t\r\n"), "\n")
	return title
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
