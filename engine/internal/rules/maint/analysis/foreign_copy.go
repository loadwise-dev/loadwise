package analysis

import (
	"encoding/json"
	"path"
	"slices"
	"strings"
	"unicode"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	releasedLibraryReason = "The banner gives this file its own release number, author, open source licence and web page, as a separately published library has. Check upstream before editing the copy."
	uncheckedCopyReason   = "The full licence near the top belongs to the authors of a project that this project's own licence and manifest do not name, and the file switches off lint or type checks. Check upstream before editing the copy."
)

// A licence further down covers one helper of an authored file.
const (
	copyHeaderBytes = 1024
	minProjectName  = 4
)

var (
	licenceGrant = regexp.MustCompile(`(?i)permission is hereby granted|redistribution and use in source`)
	openLicence  = regexp.MustCompile(`(?i)permission is hereby granted|redistribution and use in source|\b(?:MIT|BSD|Apache|ISC|[AL]?GPL)\b[^\n]{0,20}\blicen[cs]e|\blicen[cs]e[ds]?\b[^\n]{0,20}\b(?:MIT|BSD|Apache|ISC|[AL]?GPL)\b`)
	// Such a header points to the licence of the project that holds the file.
	projectLicence = regexp.MustCompile(`(?i)\blicen[cs]e(?:\.(?:txt|md))?\s+file\b|\blicen[cs]e\.(?:txt|md)\b|\bproject root\b|\broot of (?:this|the)\b`)
	releasedTitle  = regexp.MustCompile(`(?i)^([\w.$][\w.$ -]*?)[\s,:-]+(?:version\s+|ver\.?\s*)?v?\d+\.\d+`)
	rightsHolder   = regexp.MustCompile(`(?i)\bcopyright\s*(?:(?:\(c\)|©|&copy;)[\s\d,–-]*|\d[\s\d,–-]*)(?:present\s+)?(?:by\s+)?([^\r\n<(]+)`)
	// A person can sign a file of an employer, or one contributed to somebody else's project. "The Moss Authors" is a project.
	projectAuthors = regexp.MustCompile(`(?i)^(?:the\s+)?[\w.-]+(?:\s+[\w.-]+)?\s+(?:authors|contributors)\b`)
	// A line that is only an address, without the top-level domain. An address inside a sentence is a reference.
	homepageLine = regexp.MustCompile(`(?im)^[\s*/!]*(?:@?(?:homepage|website|url|project|repository|github)\s*:?\s+)?https?://([^\s/]+)\.[a-z]+(/\S*)?\s*$`)
	sourceView   = regexp.MustCompile(`/(?:blob|tree|issues|pull)/`)
	checksOff    = regexp.MustCompile(`(?m)^\s*(?:/\*\s*(?:(?:eslint|oxlint|tslint)[-:]disable|@ts-nocheck)\s*\*/|//\s*@ts-nocheck\b)`)
	holderWord   = regexp.MustCompile(`[\p{L}\p{N}]{3,}`)
)

// Words that say what kind of holder or address this is, not whose.
var commonHolderWords = map[string]bool{
	"the": true, "and": true, "inc": true, "llc": true, "ltd": true, "gmbh": true, "corp": true, "corporation": true, "company": true,
	"authors": true, "author": true, "contributors": true, "others": true, "other": true, "all": true, "rights": true, "reserved": true,
	"team": true, "project": true, "foundation": true, "software": true,
	"git": true, "http": true, "https": true, "www": true, "com": true, "org": true, "net": true, "github": true, "gitlab": true,
}

// projectOwner is what the licences and the manifests around a file say about who maintains it.
type projectOwner struct {
	names []string
	words map[string]bool
	// The name of a project alone does not say who owns it.
	hasHolder bool
	// A manifest or licence that is there but was not read, such as one over the size limit, can name the author too.
	incomplete bool
}

func readProjectOwner(files vfs.FS, root, file string) projectOwner {
	root = strings.TrimSuffix(strings.ReplaceAll(root, "\\", "/"), "/")
	owner := projectOwner{words: make(map[string]bool)}
	owner.addName(path.Base(root))
	for folder := path.Dir(file); ; folder = path.Dir(folder) {
		isRoot := folder == "." || folder == "/"
		isPackage := false
		for _, name := range []string{"package.json", "composer.json", "bower.json"} {
			manifest := owner.read(files, path.Join(root, folder, name))
			isPackage = isPackage || manifest != ""
			owner.addManifest(manifest)
		}
		if isRoot || isPackage {
			owner.addLicences(files, path.Join(root, folder))
		}
		if isRoot {
			return owner
		}
	}
}

func (owner *projectOwner) read(files vfs.FS, name string) string {
	text := pinnedMetadata(files, name)
	owner.incomplete = owner.incomplete || text == "" && files.FileExists(name)
	return text
}

func (owner *projectOwner) addLicences(files vfs.FS, folder string) {
	for _, name := range []string{"LICENSE", "LICENSE.md", "LICENSE.txt", "LICENCE", "COPYING"} {
		for _, match := range rightsHolder.FindAllStringSubmatch(owner.read(files, path.Join(folder, name)), -1) {
			// The GNU licences carry the copyright of their own text.
			if !strings.Contains(match[1], "Free Software Foundation") {
				owner.addHolder(match[1])
			}
		}
	}
}

func (owner *projectOwner) addName(name string) {
	if plain := plainName(name); len(plain) >= minProjectName {
		owner.names = append(owner.names, plain)
	}
	for _, word := range holderWords(name) {
		owner.words[word] = true
	}
}

func (owner *projectOwner) addHolder(holder string) {
	owner.addName(holder)
	owner.hasHolder = owner.hasHolder || len(holderWords(holder)) > 0
}

func (owner *projectOwner) addManifest(text string) {
	var manifest struct {
		Name                                                             string
		Author, Authors, Contributors, Maintainers, Repository, Homepage any
	}
	if text == "" {
		return
	}
	if json.Unmarshal([]byte(text), &manifest) != nil {
		owner.incomplete = true
		return
	}
	scope, name, scoped := strings.Cut(manifest.Name, "/")
	if scoped {
		owner.addHolder(scope)
		owner.addName(name)
	} else {
		owner.addName(scope)
	}
	owner.addHolders([]any{manifest.Author, manifest.Authors, manifest.Contributors, manifest.Maintainers, manifest.Repository, manifest.Homepage})
}

// addHolders accepts every form of these fields: a text, an object with a name or an address, or a list of them.
func (owner *projectOwner) addHolders(value any) {
	switch entry := value.(type) {
	case string:
		owner.addHolder(entry)
	case []any:
		for _, item := range entry {
			owner.addHolders(item)
		}
	case map[string]any:
		for _, item := range entry {
			owner.addHolders(item)
		}
	}
}

func (owner *projectOwner) isNamedIn(comments string) bool {
	plain := plainName(comments)
	return slices.ContainsFunc(owner.names, func(name string) bool { return strings.Contains(plain, name) })
}

func holderWords(holder string) []string {
	words := holderWord.FindAllString(strings.ToLower(holder), -1)
	return slices.DeleteFunc(words, func(word string) bool { return commonHolderWords[word] })
}

func plainName(name string) string {
	return strings.Map(func(char rune) rune {
		if unicode.IsLetter(char) || unicode.IsDigit(char) {
			return unicode.ToLower(char)
		}
		return -1
	}, name)
}

// openingNotices returns the comments above the first function or class. Shims and imports can precede the notice of the
// author, but a notice right above a later statement covers only that statement.
func openingNotices(source *ast.SourceFile) []string {
	text := source.Text()
	notices := []string{}
	collect := func(statement *ast.Node, first bool) {
		start, end, noticeEnd := -1, -1, -1
		for comment := range scanner.GetLeadingCommentRanges(nil, text, statement.Pos()) {
			// A run of line comments is one notice.
			joins := start >= 0 && strings.HasPrefix(text[start:], "//") && strings.HasPrefix(text[comment.Pos():], "//") &&
				strings.Count(text[end:comment.Pos()], "\n") <= 1
			if joins {
				noticeEnd = comment.End()
				notices[len(notices)-1] = text[start:noticeEnd]
			} else if comment.Pos() < copyHeaderBytes {
				start, noticeEnd = comment.Pos(), comment.End()
				notices = append(notices, text[start:noticeEnd])
			}
			end = comment.End()
		}
		if !first && start >= 0 && noticeEnd == end && strings.Count(text[end:tsx.Start(source, statement)], "\n") <= 1 {
			notices = notices[:len(notices)-1]
		}
	}
	for index, statement := range source.Statements.Nodes {
		collect(statement, index == 0)
		if !ast.IsImportDeclaration(statement) && !ast.IsVariableStatement(statement) || tsx.Start(source, statement) >= copyHeaderBytes {
			break
		}
	}
	return notices
}

func libraryName(file string) string {
	stem, _, _ := strings.Cut(path.Base(file), ".min.")
	return plainName(strings.TrimSuffix(stem, path.Ext(stem)))
}

// isReleasedLibrary recognises "Pixeltrace 1.2.4" with a copyright and https://moss.example/pixeltrace at the top of
// pixeltrace.js. Authors also give a version and a licence to files of their own project, so the web page has to name the
// file and must not be a page of the project.
func (owner *projectOwner) isReleasedLibrary(notice, name string) bool {
	if len(name) < minProjectName || !openLicence.MatchString(notice) || !namesHolder(notice) {
		return false
	}
	title, _, _ := strings.Cut(strings.TrimLeft(notice, "/*! \t\r\n"), "\n")
	release := releasedTitle.FindStringSubmatch(title)
	if release == nil || plainName(strings.TrimSuffix(release[1], ".js")) != name {
		return false
	}
	return slices.ContainsFunc(homepageLine.FindAllStringSubmatch(notice, -1), func(address []string) bool {
		page := plainName(address[1] + address[2])
		return strings.Contains(page, name) && !sourceView.MatchString(address[2]) && !owner.publishes(page)
	})
}

func (owner *projectOwner) publishes(page string) bool {
	for word := range owner.words {
		if strings.Contains(page, word) {
			return true
		}
	}
	return false
}

func namesHolder(notice string) bool {
	return slices.ContainsFunc(rightsHolder.FindAllStringSubmatch(notice, -1), func(holder []string) bool {
		return len(holderWords(holder[1])) > 0
	})
}

// sharesRights is true for a library that the project changed and added its own copyright to.
func (owner *projectOwner) sharesRights(notices string) bool {
	return slices.ContainsFunc(rightsHolder.FindAllStringSubmatch(notices, -1), func(holder []string) bool {
		return slices.ContainsFunc(holderWords(holder[1]), func(word string) bool { return owner.words[word] })
	})
}

func isLicenceOfOtherProject(notice string) bool {
	return licenceGrant.MatchString(notice) && slices.ContainsFunc(rightsHolder.FindAllStringSubmatch(notice, -1), func(holder []string) bool {
		return projectAuthors.MatchString(holder[1])
	})
}

func foreignCopyReason(files vfs.FS, source *ast.SourceFile, root, file string) string {
	if files == nil || root == "" {
		return ""
	}
	notices := openingNotices(source)
	joined := strings.Join(notices, "\n")
	if !openLicence.MatchString(joined) || projectLicence.MatchString(joined) {
		return ""
	}
	unchecked := checksOff.MatchString(joined) && slices.ContainsFunc(notices, isLicenceOfOtherProject)
	if !unchecked && !homepageLine.MatchString(joined) {
		return ""
	}
	owner := readProjectOwner(files, root, file)
	if owner.incomplete || owner.isNamedIn(joined) || owner.sharesRights(joined) {
		return ""
	}
	name := libraryName(file)
	if slices.ContainsFunc(notices, func(notice string) bool { return owner.isReleasedLibrary(notice, name) }) {
		return releasedLibraryReason
	}
	if unchecked && owner.hasHolder {
		return uncheckedCopyReason
	}
	return ""
}

func contextualizeForeignCopy(files vfs.FS, source *ast.SourceFile, root, file string, findings []*rule.Finding) {
	isOpen := func(finding *rule.Finding) bool { return finding.String("contextualReason") == "" }
	if !slices.ContainsFunc(findings, isOpen) {
		return
	}
	reason := foreignCopyReason(files, source, root, file)
	if reason == "" {
		return
	}
	for index, finding := range findings {
		if isOpen(finding) {
			findings[index] = withModuleReason(finding, reason)
		}
	}
}
