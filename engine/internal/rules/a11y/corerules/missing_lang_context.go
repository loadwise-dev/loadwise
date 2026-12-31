package corerules

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	maxPackageDepth      = 6
	maxLanguageSources   = 2000
	maxLanguageDirectory = 8
)

// Comments, scripts, styles and the title are not page content, nor is the notice an application shows without scripts.
var invisibleMarkup = regexp.MustCompile(`(?is)<!--.*?-->|<script\b.*?</script\s*>|<style\b.*?</style\s*>|<title\b.*?</title\s*>|<noscript\b.*?</noscript\s*>`)
var markupTag = regexp.MustCompile(`(?s)<[^<>"']*(?:(?:"[^"]*"|'[^']*')[^<>"']*)*>`)

// An attribute that names something, or that a server or client template fills with text.
var textAttribute = regexp.MustCompile(`(?i)\s(?:alt|title|placeholder|aria-label|value|label|content-desc|(?:th|v|ng|x|data-th|data-i18n)[:-][\w:-]+|data-i18n|translate|i18n)\s*=\s*["']?[^"'\s>]`)
var bodyStart = regexp.MustCompile(`(?i)<body\b`)
var scriptNamesLanguage = regexp.MustCompile(`\.lang\b|["']lang["']`)
var scriptTag = regexp.MustCompile(`(?i)<script\b`)
var mountPoint = regexp.MustCompile(`<(?:[a-z][a-z0-9]*-[a-z0-9-]*(?:\s[^<>]*)?|div\s[^<>]*\bid=["'](?:root|app)["'][^<>]*)>\s*</`)
var externalScript = regexp.MustCompile(`(?i)<script\b[^<>]*\ssrc\s*=`)

// hasNoPageText is true when the markup itself holds nothing a screen reader would pronounce below the head.
func hasNoPageText(text string) bool {
	visible := visibleMarkup(text)
	return !textAttribute.MatchString(visible) && len(wordsOf(visible)) == 0
}

// visibleMarkup is the body, or the whole text of a page without one, less the parts that are not page content.
func visibleMarkup(text string) string {
	visible := invisibleMarkup.ReplaceAllString(text, " ")
	if start := bodyStart.FindStringIndex(visible); start != nil {
		return visible[start[0]:]
	}
	return visible
}

func wordsOf(markup string) []string {
	return strings.Fields(strings.ReplaceAll(markupTag.ReplaceAllString(markup, " "), "&nbsp;", " "))
}

// The root alone, or with at most an empty title and a body holding a non-breaking space, as guards against folder
// listings are. Anything more, even a charset or an empty body, may be a page that a build or a host fills.
var blankPage = regexp.MustCompile(`(?i)^\x{FEFF}?\s*(?:<!doctype[^<>]*>\s*)?<html[^<>]*>\s*(?:<head>\s*(?:<title>\s*</title>\s*)?</head>\s*)?` +
	`(?:<body>\s*(?:&nbsp;\s*)+</body>\s*)?</html>\s*$`)

// The whole page a PHP framework puts in each folder, so that asking a web server for the folder lists nothing.
var folderGuardPage = regexp.MustCompile(`(?i)^\x{FEFF}?\s*(?:<!doctype[^<>]*>\s*)?<html[^<>]*>\s*<head>\s*<title>\s*403 Forbidden\s*</title>\s*</head>\s*` +
	`<body>\s*<p>\s*Directory access is forbidden\.\s*</p>\s*</body>\s*</html>\s*$`)

// A web server answers for a folder with its index page only.
func isFolderGuardPage(document *template.MarkupDocument) bool {
	name := strings.ToLower(tspath.GetBaseFileName(document.File))
	return (name == "index.html" || name == "index.htm") && folderGuardPage.MatchString(document.Text)
}

// textlessPageReason covers pages with nothing to pronounce in their markup: untitled rigs and stubs, and application
// shells whose own code sets the language when it renders the content.
func textlessPageReason(fileSystem vfs.FS, document *template.MarkupDocument) string {
	text := document.Text
	if !hasNoPageText(text) {
		return ""
	}
	if blankPage.MatchString(text) {
		return "This page holds no title, text, elements or scripts, so there is nothing to read in a language."
	}
	// An application shell is titled or loads its bundle. A page with neither and no text is a harness, a layout or a stub.
	if !strings.Contains(strings.ToLower(text), "<title") && !externalScript.MatchString(text) && scriptTag.MatchString(text) &&
		// A script that handles the language is judged by what it does, not by the page being empty.
		!scriptNamesLanguage.MatchString(text) {
		return "This page has no title and no text of its own. Check whether anyone reads it before adding a language."
	}
	// A build may inject the bundle, leaving only the element the application mounts into.
	if scriptTag.MatchString(text) || mountPoint.MatchString(text) {
		return packageLanguageReason(fileSystem, document)
	}
	return ""
}

// documentLanguageWrite are the statements that set the language, each short and with its `lang` near the end.
var documentLanguageWrite = regexp.MustCompile(`documentElement[?!]?\.lang\s*=[^=]|` +
	`documentElement[?!]?\.setAttribute\(\s*["'\x60]lang["'\x60]|` +
	`(?:^|[^.\w$]|\bwindow\.)document\.(?:head|body)[?!]*\.parent(?:Element|Node)[?!]*\.(?:lang\s*=[^=]|setAttribute\(\s*["'\x60]lang["'\x60])|` +
	`\bhtml(?:El|Element|Tag|Node|Root)?[?!]?\.lang\s*=[^=]|` +
	`(?:querySelector\(\s*["'\x60]html["'\x60]\s*\)|getElementsByTagName\(\s*["'\x60]html["'\x60]\s*\)\[0\]|\bhtml(?:El|Element|Tag)?)[?!]*\.(?:lang\s*=[^=]|setAttribute\(\s*["'\x60]lang["'\x60])|` +
	`\$\(\s*["'\x60](?:html|:root)["'\x60]\s*\)\.(?:attr|prop)\(\s*(?:\{\s*)?["'\x60]?lang\b`)

// Head managers take the language among other attributes, which can stand far from the name of the element.
var headManagerLanguage = regexp.MustCompile(`\bhtmlAttrs\s*:\s*\{[^{}]*\blang\b|` +
	`<Helmet\b[^<>]*>(?:[^<]|<[^h/]|</[^H])*<html\s[^<>]*\blang=`)

// What stands before and after the `lang` of a statement that sets the language.
const (
	languageWriteLead = 200
	languageWriteTail = 40
)

// matchesLanguageWrite looks only around each `lang`: the pattern is slow over whole files, and every source file of a
// project may be searched.
func matchesLanguageWrite(source string) bool {
	if (strings.Contains(source, "htmlAttrs") || strings.Contains(source, "<Helmet")) && headManagerLanguage.MatchString(source) {
		return true
	}
	for from := 0; ; {
		next := strings.Index(source[from:], "lang")
		if next < 0 {
			return false
		}
		at := from + next
		from = at + len("lang")
		if documentLanguageWrite.MatchString(source[max(0, at-languageWriteLead):min(len(source), from+languageWriteTail)]) {
			return true
		}
	}
}

// nearestPackage is the closest folder above the file that holds a package.json.
func nearestPackage(fileSystem vfs.FS, file string) string {
	directory := tspath.GetDirectoryPath(tspath.NormalizePath(file))
	for range maxPackageDepth {
		if fileSystem.FileExists(tspath.CombinePaths(directory, "package.json")) {
			return directory
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	return ""
}

// sourceEvidence is something a package's own code may do; its key holds the answer per package directory.
type sourceEvidence struct {
	key     *rule.Key[*sync.Map]
	matches func(source string) bool
}

var documentLanguageEvidence = sourceEvidence{
	key:     rule.NewKey[*sync.Map]("a11y.package-document-language"),
	matches: writesDocumentLanguage,
}

func packageSetsDocumentLanguage(fileSystem vfs.FS, file string) bool {
	return packageSourcesShow(fileSystem, file, documentLanguageEvidence)
}

// packageSourcesShow walks a package's sources once per scan where programs may share what they read, since
// many pages of one package ask. An answer reached past a failed listing or read is not shared.
func packageSourcesShow(fileSystem vfs.FS, file string, evidence sourceEvidence) bool {
	if fileSystem == nil || !isAbsolutePath(file) {
		return false
	}
	directory := nearestPackage(fileSystem, file)
	if directory == "" {
		return false
	}
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		found, _ := searchPackageSources(fileSystem, directory, evidence.matches)
		return found
	}
	shared := evidence.key.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	if known, ok := shared.Load(directory); ok {
		return known.(bool)
	}
	found, complete := searchPackageSources(fileSystem, directory, evidence.matches)
	if complete {
		shared.Store(directory, found)
	}
	return found
}

func isLanguageSource(name string) bool {
	if strings.HasSuffix(name, ".d.ts") || strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") {
		return false
	}
	return slices.ContainsFunc([]string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".vue", ".svelte"}, func(extension string) bool {
		return strings.HasSuffix(name, extension)
	})
}

// Folders where application code lives, by convention; the page of a shell is often in or beside one of them.
var applicationFolders = []string{"src", "app", "client", "lib", "frontend", "renderer", "resources/js", "imports"}

// searchPackageSources reads the package's application folders; complete is false when something there could not be read.
func searchPackageSources(fileSystem vfs.FS, directory string, matches func(string) bool) (found, complete bool) {
	remaining := maxLanguageSources
	complete = true
	for _, folder := range applicationFolders {
		root := tspath.CombinePaths(directory, folder)
		if !fileSystem.DirectoryExists(root) {
			continue
		}
		foundHere, completeHere := searchSourceFolder(fileSystem, root, &remaining, matches)
		complete = complete && completeHere
		if foundHere {
			return true, complete
		}
	}
	return false, complete
}

func searchSourceFolder(fileSystem vfs.FS, root string, remaining *int, matches func(string) bool) (found, complete bool) {
	return searchSourceFolderExcept(fileSystem, root, remaining, func(string, vfs.DirEntry) bool { return false }, matches)
}

// searchSourceFolderExcept is searchSourceFolder without the folders and files that excluded names.
func searchSourceFolderExcept(fileSystem vfs.FS, root string, remaining *int, excluded func(string, vfs.DirEntry) bool,
	matches func(string) bool) (found, complete bool) {
	complete = true
	err := fileSystem.WalkDir(root, func(path string, entry vfs.DirEntry, err error) error {
		switch {
		case err != nil:
			complete = false
		case entry.IsDir():
			depth := strings.Count(strings.TrimPrefix(tspath.NormalizePath(path), root), "/")
			if entry.Name() == "node_modules" || depth > maxLanguageDirectory || excluded(path, entry) {
				return fs.SkipDir
			}
		case *remaining > 0 && isLanguageSource(entry.Name()) && !excluded(path, entry):
			*remaining--
			source, err := system.ReadBoundedSource(fileSystem, path, "Document language source")
			// A source over the size limit is left out on every attempt.
			var oversized *system.RangeError
			complete = complete && (err == nil || errors.As(err, &oversized))
			if err == nil && matches(source) {
				found = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return found, complete && err == nil
}

func writesDocumentLanguage(source string) bool {
	return matchesLanguageWrite(source) && matchesLanguageWrite(withoutComments(source))
}

var outputFlag = regexp.MustCompile(`(?:^|\s)(?:-o|-d|--out|--output|--out-dir|--outDir|--output-dir|--dest|--destination)[=\s]+["']?([^\s"'&|;]+)`)

// writtenByPackageScript is true when a package.json script names a folder holding the file as its output folder, as
// documentation generators and bundlers do.
func writtenByPackageScript(fileSystem vfs.FS, file string) bool {
	if fileSystem == nil || !isAbsolutePath(file) {
		return false
	}
	page := tspath.NormalizePath(file)
	directory := nearestPackage(fileSystem, page)
	for directory != "" {
		if scriptsWriteInto(fileSystem, directory, page) {
			return true
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			break
		}
		directory = nearestPackage(fileSystem, directory)
	}
	return false
}

func scriptsWriteInto(fileSystem vfs.FS, directory, page string) bool {
	text, ok := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	if !ok {
		return false
	}
	var manifest struct {
		Scripts map[string]any `json:"scripts"`
	}
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return false
	}
	for _, value := range manifest.Scripts {
		command, _ := value.(string)
		for _, match := range outputFlag.FindAllStringSubmatch(command, -1) {
			output := tspath.GetNormalizedAbsolutePath(match[1], directory)
			if output != directory && strings.HasPrefix(page, strings.TrimSuffix(output, "/")+"/") {
				return true
			}
		}
	}
	return false
}

// Folders that tools and test runners own by naming convention.
var toolOwnedPath = regexp.MustCompile(`(?i)(?:^|/)(?:__demos?__|__generated__|__snapshots__|__fixtures__|[\w.-]*[-_](?:e2e|test-e2e)|(?:e2e|test-e2e)[-_][\w.-]*)/`)

// unreadDocumentReason says why a page without a language is probably not one a person reads or edits by hand.
func unreadDocumentReason(fileSystem vfs.FS, document *template.MarkupDocument) string {
	if toolOwnedPath.MatchString(scopedDocumentPath(fileSystem, document.File)) {
		return "This page is in a demo, generated or end-to-end test folder. Check whether anyone reads it or whether a tool writes it."
	}
	if partsNameTheirLanguage(document) {
		return "Each part of this page names its own language. Check the title and any text a script adds."
	}
	if isFolderGuardPage(document) {
		return "This page is only the stock guard a framework puts in a folder so that the folder is not listed. Check whether anyone needs to read it."
	}
	if refreshesAtOnce.MatchString(document.Text) {
		return "This page redirects as soon as it loads. Check the language of the destination page."
	}
	if reason := textlessPageReason(fileSystem, document); reason != "" {
		return reason
	}
	if reason := unpublishedPageReason(document, scopedDocumentPath(fileSystem, document.File)); reason != "" {
		return reason
	}
	if serverFillsHead(document.Text) {
		return "A template variable fills part of the head of this page. Check whether that content sets the document language."
	}
	if loadsOwnScript(document) && mountPoint.MatchString(document.Text) {
		if reason := packageLanguageReason(fileSystem, document); reason != "" {
			return reason
		}
	}
	if reason := bundledShellLanguageReason(fileSystem, document); reason != "" {
		return reason
	}
	if pageScriptSetsLanguage(fileSystem, document) {
		return "A script this page loads sets the document language."
	}
	if writtenByPackageScript(fileSystem, document.File) {
		return "A package script writes into this folder. Change the generator or its template instead of this output."
	}
	return ""
}

const maxPageScripts = 20

// Older applications list every file of theirs in the page, the one that sets the language often far down.
const maxLanguagePageScripts = 60

// pageScriptSetsLanguage reads the page's own script files, not libraries or other sites'.
func pageScriptSetsLanguage(fileSystem vfs.FS, document *template.MarkupDocument) bool {
	if fileSystem == nil || !isAbsolutePath(document.File) {
		return false
	}
	directory := tspath.GetDirectoryPath(tspath.NormalizePath(document.File))
	read := 0
	for _, element := range template.WalkElements(document.Roots) {
		source, _ := template.StaticAttributeText(element, "src")
		source, _, _ = strings.Cut(source, "?")
		if element.TagName != "script" || !strings.HasSuffix(source, ".js") || strings.HasSuffix(source, ".min.js") || strings.Contains(source, "//") {
			continue
		}
		if read++; read > maxLanguagePageScripts {
			return false
		}
		path := tspath.NormalizePath(tspath.CombinePaths(directory, strings.TrimPrefix(source, "/")))
		text, err := system.ReadBoundedSource(fileSystem, path, "Page script")
		if err == nil && writesDocumentLanguage(text) {
			return true
		}
	}
	return false
}
