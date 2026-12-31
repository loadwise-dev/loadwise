package corerules

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// maxFollowedModules bounds the modules read for one page. A larger application counts as not fully followed.
const maxFollowedModules = 300

var importedModule = regexp.MustCompile(`(?:\bfrom|\bimport|\brequire)\s*\(?\s*["'\x60]([^"'\x60\s]+)["'\x60]`)

// These load modules by a pattern, so the names in the source do not tell which.
var patternImport = regexp.MustCompile(`\bimport\.meta\.glob|\brequire\.context\b|\b(?:import|require)\(\s*(?:[^"'\x60\s)]|\x60[^\x60]*\$\{)`)
var assetModule = regexp.MustCompile(`(?i)\.(?:css|scss|sass|less|styl|json|svg|png|jpe?g|gif|webp|avif|woff2?|ttf|html?|md|txt|wasm|ya?ml)(?:\?.*)?$`)

var moduleEndings = []string{"", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".vue", ".svelte", "/index.ts", "/index.tsx", "/index.js", "/index.jsx"}

// withoutComments scans by hand, since a page can lead to hundreds of modules. The addresses in https://a and image/* are
// no comments, so a mark counts only after the characters that code puts before one.
func withoutComments(source string) string {
	var code strings.Builder
	written := 0
	for _, comment := range commentsOf(source) {
		code.WriteString(source[written:comment.start] + " ")
		written = comment.end
	}
	return code.String() + source[written:]
}

type commentSpan struct{ start, end int }

// commentsOf finds the comments of a source. One that is never closed runs to the end.
func commentsOf(source string) []commentSpan {
	var comments []commentSpan
	for index := 0; index+1 < len(source); index++ {
		if source[index] != '/' || index > 0 && !strings.ContainsRune(" \t\r\n;,(){}>", rune(source[index-1])) {
			continue
		}
		var end int
		switch source[index+1] {
		case '*':
			end = strings.Index(source[index+2:], "*/") + len("*/")
		case '/':
			end = strings.IndexByte(source[index+2:], '\n')
		default:
			continue
		}
		if end < 0 || source[index+1] == '*' && end < len("*/") {
			return append(comments, commentSpan{index, len(source)})
		}
		comments = append(comments, commentSpan{index, index + 2 + end})
		index += 1 + end
	}
	return comments
}

const possibleLanguageReason = "Code of this package sets the document language. Check that this page runs it."

// packageLanguageReason says that the code of the page's package sets the document language, as far as it is known
// that this page runs that code, or "" when it does not.
func packageLanguageReason(fileSystem vfs.FS, document *template.MarkupDocument) string {
	if !packageSetsDocumentLanguage(fileSystem, document.File) {
		return ""
	}
	entries := pageModules(fileSystem, document)
	if len(entries) == 0 {
		return possibleLanguageReason
	}
	runs, followed := runsLanguageCode(fileSystem, nearestPackage(fileSystem, document.File), entries)
	switch {
	case runs:
		return "Code that this page loads sets the document language."
	case followed:
		return ""
	}
	return possibleLanguageReason
}

// isMainPage tells the page that bundlers add src/main or src/index to by default.
func isMainPage(page, packageDirectory string) bool {
	return slices.ContainsFunc([]string{"index.html", "public/index.html", "src/index.html"}, func(name string) bool {
		return page == tspath.CombinePaths(packageDirectory, name)
	})
}

// pageModules are the scripts the page starts from: those it names, and those that a bundler adds when none is a module.
// It is empty when one of them cannot be found.
func pageModules(fileSystem vfs.FS, document *template.MarkupDocument) []string {
	// A script written in the page has imports of its own.
	if importedModule.MatchString(document.Text) {
		return nil
	}
	page := tspath.NormalizePath(document.File)
	directory, packageDirectory := tspath.GetDirectoryPath(page), nearestPackage(fileSystem, document.File)
	var modules []string
	namesModule := false
	for _, element := range template.WalkElements(document.Roots) {
		source, written := template.StaticAttributeText(element, "src")
		if element.TagName != "script" || !written || strings.Contains(source, "//") {
			continue
		}
		source, _, _ = strings.Cut(source, "?")
		module := firstModule(fileSystem, []string{
			tspath.CombinePaths(directory, strings.TrimPrefix(source, "/")),
			tspath.CombinePaths(packageDirectory, strings.TrimPrefix(source, "/")),
		})
		if module == "" {
			return nil
		}
		modules = append(modules, module)
		namesModule = namesModule || template.IsStaticValue(element, "type", "module")
	}
	if namesModule {
		return modules
	}
	added := []string{strings.TrimSuffix(page, tspath.GetAnyExtensionFromPath(page, nil, false))}
	if isMainPage(page, packageDirectory) {
		added = append(added, tspath.CombinePaths(packageDirectory, "src/main"), tspath.CombinePaths(packageDirectory, "src/index"))
	}
	named := len(modules)
	for _, stem := range added {
		if module := firstModule(fileSystem, []string{stem}); module != "" {
			modules = append(modules, module)
		}
	}
	manifest, _ := fileSystem.ReadFile(tspath.CombinePaths(packageDirectory, "package.json"))
	// This plugin adds scripts that only the configuration names.
	if len(modules) == named && strings.Contains(manifest, `"html-webpack-plugin"`) {
		return nil
	}
	return modules
}

func firstModule(fileSystem vfs.FS, paths []string) string {
	for _, path := range paths {
		for _, ending := range moduleEndings {
			if name := tspath.NormalizePath(path + ending); tspath.GetAnyExtensionFromPath(name, nil, false) != "" && fileSystem.FileExists(name) {
				return name
			}
		}
	}
	return ""
}

// runsLanguageCode follows the imports from the page's modules, one level at a time. followed is false when a module of
// the project could not be told from its name, so the answer may be incomplete.
func runsLanguageCode(fileSystem vfs.FS, directory string, entries []string) (runs, followed bool) {
	manifest, _ := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	level, seen := entries, map[string]bool{}
	followed = true
	for len(level) > 0 {
		var unread []string
		for _, module := range level {
			if !seen[module] {
				seen[module] = true
				unread = append(unread, module)
			}
		}
		if len(seen) > maxFollowedModules {
			return false, false
		}
		level = nil
		for _, facts := range readLevel(fileSystem, unread, directory, manifest) {
			if facts.setsLanguage {
				return true, true
			}
			followed = followed && facts.complete
			level = append(level, facts.imports...)
		}
	}
	return false, followed
}

const moduleReaders = 8

// readLevel reads several modules at once, since most of the time goes to waiting for the disk.
func readLevel(fileSystem vfs.FS, modules []string, directory, manifest string) []moduleFacts {
	level := make([]moduleFacts, len(modules))
	var next atomic.Int64
	var readers parallel.Group
	for range min(moduleReaders, len(modules)) {
		readers.Go(func() {
			for index := int(next.Add(1)) - 1; index < len(modules); index = int(next.Add(1)) - 1 {
				level[index] = moduleFactsOf(fileSystem, modules[index], directory, manifest)
			}
		})
	}
	readers.Wait()
	return level
}

type moduleFacts struct {
	setsLanguage bool
	complete     bool
	imports      []string
}

var moduleFactsKey = rule.NewKey[*sync.Map]("a11y.language-module-facts")

// moduleIdentity names the package too, since its folder and dependencies decide what an import means.
type moduleIdentity struct{ module, directory string }

// moduleFactsOf reads a module once per scan where programs may share what they read, since pages share modules.
func moduleFactsOf(fileSystem vfs.FS, module, directory, manifest string) moduleFacts {
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		facts, _ := readModuleFacts(fileSystem, module, directory, manifest)
		return facts
	}
	shared := moduleFactsKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	if known, found := shared.Load(moduleIdentity{module, directory}); found {
		return known.(moduleFacts)
	}
	facts, read := readModuleFacts(fileSystem, module, directory, manifest)
	if read {
		shared.Store(moduleIdentity{module, directory}, facts)
	}
	return facts
}

func readModuleFacts(fileSystem vfs.FS, module, directory, manifest string) (facts moduleFacts, read bool) {
	source, err := system.ReadBoundedSource(fileSystem, module, "Page module")
	if err != nil {
		return moduleFacts{}, false
	}
	source = withoutComments(source)
	facts = moduleFacts{setsLanguage: writesDocumentLanguage(source), complete: !patternImport.MatchString(source)}
	for _, match := range importedModule.FindAllStringSubmatch(source, -1) {
		name := match[1]
		if assetModule.MatchString(name) {
			continue
		}
		if imported := resolveModule(fileSystem, module, directory, name); imported != "" {
			facts.imports = append(facts.imports, imported)
		} else if !isDependency(manifest, name) {
			facts.complete = false
		}
	}
	return facts, true
}

// resolveModule reads an alias such as `@/locale` as a path below the source folder.
func resolveModule(fileSystem vfs.FS, module, directory, name string) string {
	if strings.HasPrefix(name, ".") {
		path := tspath.CombinePaths(tspath.GetDirectoryPath(module), name)
		// TypeScript names the compiled file.
		return firstModule(fileSystem, []string{path, strings.TrimSuffix(path, ".js")})
	}
	alias, rest, nested := strings.Cut(name, "/")
	if !nested || alias != "@" && alias != "~" && alias != "src" {
		return ""
	}
	return firstModule(fileSystem, []string{tspath.CombinePaths(directory, "src", rest), tspath.CombinePaths(directory, rest)})
}

func isDependency(manifest, name string) bool {
	if strings.HasPrefix(name, "node:") {
		return true
	}
	parts := strings.SplitN(name, "/", 3)
	dependency := parts[0]
	if strings.HasPrefix(dependency, "@") && len(parts) > 1 {
		dependency += "/" + parts[1]
	}
	return strings.Contains(manifest, `"`+dependency+`":`)
}
