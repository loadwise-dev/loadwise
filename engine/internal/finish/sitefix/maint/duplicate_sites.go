package maint

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	maintgraph "github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// site-fixes/duplicates.ts, duplicate-implementation: keeps one top-level function and makes every other copy call
// it. Applied only when each name the copies use resolves to the same binding, so the call runs exactly the code the
// copy ran.

// Importing one decorated class module from the other can introduce a cycle or execute decorators earlier. A new,
// independent module is an alternative for identical private helpers whose only consumers call them.
const maximumSharedHelperLines = 30

// Each of these files starts a package or a TypeScript project of its own.
var projectMarkers = []string{"package.json", "tsconfig.json"}

var (
	helperDocMarker      = jsre.MustCompile(`@|eslint|prettier`, "")
	typeScriptImportPath = jsre.MustCompile(`\.[cm]?tsx?$`, "")
)

// posixCwd stands in for process.cwd() where path.relative compares two project-relative paths: deep enough that no
// `..` of a project path reaches its root, so the result is the one any working directory gives.
const posixCwd = "/0/1/2/3/4/5/6/7/8/9/a/b/c/d/e/f"

func (r *run) cwd() string {
	if r.paths().IsWindows() {
		return `C:\0\1\2\3\4\5\6\7\8\9\a\b\c\d\e\f`
	}
	return posixCwd
}

// readDir is fs.readdirSync of a project folder; the JavaScript throws, and builds no fix, when it cannot be read.
func (r *run) readDir(folder string) []string {
	if r.options.Project == nil {
		panic(undecidedTypeOrder{})
	}
	names, ok := r.options.Project.ReadDir(folder)
	if !ok {
		panic(jsThrow{})
	}
	return names
}

func (r *run) projectRoot(site *duplicateSite) string {
	if r.options.Project != nil {
		return r.options.Project.Root()
	}
	return r.resolve(append([]string{site.fileName()}, parentSteps(site.file)...)...)
}

// parentSteps is file.split('/').map(() => '..').
func parentSteps(file string) []string {
	steps := make([]string, strings.Count(file, "/")+1)
	for index := range steps {
		steps[index] = ".."
	}
	return steps
}

func (r *run) shareSiblingHelper(sites []*duplicateSite, typeChecker *checker.Checker) *sitefix.Result {
	for _, site := range sites {
		if !r.canonicalCandidate(site) {
			return nil
		}
	}
	first := sites[0]
	helper := first.fn.Name().Text()
	implementation := text(first.fn)
	helperDoc := leadingDoc(first.fn, first.source)
	if !lowerCamelName.Test(helper) || lineCount(implementation) > maximumSharedHelperLines || helperDocMarker.Test(helperDoc) {
		return nil
	}
	paths := r.paths()
	folder := paths.Dirname(first.file)
	neighbors := r.readDir(nodepath.Posix.Dirname(normalizeSlashes(first.file)))
	stem := moduleStem(helper, neighbors)
	sources := make([]*ast.SourceFile, len(sites))
	for index, site := range sites {
		sources[index] = site.source
	}
	header, headerOK := sharedLicense(sources)
	occupiedNames := append(append([]string(nil), neighbors...), claimedModuleNames(normalizeSlashes(folder), r.claimedModules())...)
	if !headerOK || occupiedModuleName(stem, occupiedNames) != "" {
		return nil
	}
	file := nodepath.Posix.Join(normalizeSlashes(folder), stem+".ts")
	for _, site := range sites {
		if maintgraph.CrossesBoundary(r.options.Boundaries, site.file, file) {
			return nil
		}
	}
	var targets []sitefix.Target
	for _, site := range sites {
		fn, source := site.fn, site.source
		if paths.Dirname(site.file) != folder || !strings.HasSuffix(site.file, ".ts") || len(modifierNodes(fn)) > 0 ||
			text(fn) != implementation || leadingDoc(fn, source) != helperDoc || !isolatedHelper(site, typeChecker) {
			return nil
		}
		if !ownsLines(fn) {
			return nil
		}
		var relativeImports []*ast.Node
		for _, statement := range moduleImports(source) {
			if specifier, _ := moduleSpecifierText(statement); strings.HasPrefix(specifier, ".") {
				relativeImports = append(relativeImports, statement)
			}
		}
		if len(relativeImports) == 0 {
			return nil
		}
		for _, statement := range relativeImports {
			if specifier, _ := moduleSpecifierText(statement); typeScriptImportPath.Test(specifier) {
				return nil
			}
		}
		lastRelative := relativeImports[len(relativeImports)-1]
		specifier := r.relativeSpecifier(site.file, file, source)
		quote := quoteOf(source)
		// The new import joins the file's own relative imports, after the last of them.
		content := source.Text()
		importAt := lineEnd(content, lastRelative.End())
		importText := newlineOf(content) + "import { " + helper + " } from " + quote + specifier + quote + ";"
		edits, ok := withInsertion([]sitefix.Edit{removal(fn, source)}, sitefix.Edit{Start: importAt, End: importAt, NewText: importText})
		if !ok {
			return nil
		}
		targets = append(targets, sitefix.Target{File: site.file, Edits: edits})
	}
	return &sitefix.Result{
		Targets:                   targets,
		CreatedModule:             &sitefix.CreatedModule{File: file, Text: header + helperDoc + "export " + implementation + newlineOf(first.source.Text())},
		RequiresReview:            true,
		RequiresExplicitSelection: true,
		Note:                      "Moves identical module-private helpers into a new sibling module. Verify that this helper should evolve with both consumers and is included by your build.",
	}
}

// ownerFolder is the nearest folder at or above the site, inside the scanned project, that holds the marker.
func (r *run) ownerFolder(site *duplicateSite, marker string) string {
	paths := r.paths()
	projectRoot := r.resolve(append([]string{site.fileName()}, parentSteps(site.file)...)...)
	folder := nodepath.Posix.Dirname(normalizeSlashes(site.file))
	for folder != "." {
		path := tspath.NormalizePath(paths.Join(projectRoot, folder, marker))
		if r.options.FS.FileExists(path) || r.options.FS.DirectoryExists(path) {
			break
		}
		next := nodepath.Posix.Dirname(folder)
		if next == folder {
			panic(jsThrow{})
		}
		folder = next
	}
	return folder
}

// shareOneProject: a copy in another workspace package or TypeScript project would have to import that package's
// source by relative path, which its own build and published output cannot follow.
func (r *run) shareOneProject(sites []*duplicateSite) bool {
	for _, marker := range projectMarkers {
		owner := r.ownerFolder(sites[0], marker)
		for _, site := range sites[1:] {
			if r.ownerFolder(site, marker) != owner {
				return false
			}
		}
	}
	return true
}

func (r *run) compatibleSites(finding *jsv.Object) []*duplicateSite {
	locations := []*jsv.Object{finding}
	if related, ok := finding.Array("related"); ok {
		for _, entry := range related {
			location, isObject := entry.(*jsv.Object)
			if !isObject {
				return nil
			}
			locations = append(locations, location)
		}
	}
	var sites []*duplicateSite
	for _, location := range locations {
		site := r.siteAt(location)
		if site == nil {
			return nil
		}
		sites = append(sites, site)
	}
	if r.options.FS == nil {
		panic(undecidedTypeOrder{})
	}
	if !r.shareOneProject(sites) {
		return nil
	}
	// Grouping folds non-null assertions into optional chains, but replacing one with the other can turn an exception
	// into undefined or vice versa.
	key, ok := maintgraph.CanonicalKey(sites[0].source, sites[0].fn, true)
	if !ok {
		return nil
	}
	for _, site := range sites[1:] {
		if other, otherOK := maintgraph.CanonicalKey(site.source, site.fn, true); !otherOK || other != key {
			return nil
		}
	}
	return sites
}

func (r *run) duplicateImplementation(input sitefix.Input) *sitefix.Result {
	sites := r.compatibleSites(input.Finding)
	if sites == nil {
		return nil
	}
	allArrows, allMethods := true, true
	for _, site := range sites {
		allArrows = allArrows && isArrowSite(site)
		allMethods = allMethods && isMethodSite(site)
	}
	if allArrows {
		if result := r.shareExportedArrows(sites); result != nil {
			return result
		}
		return r.shareConfigCallbacks(sites)
	}
	if allMethods {
		return r.shareClassMethods(sites, r.checkerFor(sites))
	}
	var candidates []*duplicateSite
	for _, site := range sites {
		if r.canonicalCandidate(site) {
			candidates = append(candidates, site)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	canonical := candidates[0]
	for _, candidate := range candidates {
		if exported(candidate.fn) {
			canonical = candidate
			break
		}
	}
	for _, site := range sites {
		if site.file != canonical.file && maintgraph.CrossesBoundary(r.options.Boundaries, site.file, canonical.file) {
			return nil
		}
	}
	typeChecker := r.checkerFor(sites)
	resolved := make([][]string, len(sites))
	canonicalIndex := 0
	for index, site := range sites {
		resolved[index] = r.bindings(typeChecker, site)
		if site == canonical {
			canonicalIndex = index
		}
	}
	canonicalBindings := resolved[canonicalIndex]
	ownFileKey := "file:" + stripExtension(r.resolve(canonical.fileName())) + "#"
	var files []string
	editsByFile := map[string][]sitefix.Edit{}
	addEdits := func(file string, edits []sitefix.Edit) {
		if _, seen := editsByFile[file]; !seen {
			files = append(files, file)
		}
		editsByFile[file] = append(editsByFile[file], edits...)
	}
	if !exported(canonical.fn) {
		at := start(canonical.fn)
		addEdits(canonical.file, []sitefix.Edit{{Start: at, End: at, NewText: "export "}})
	}
	for index, copy := range sites {
		if copy == canonical {
			continue
		}
		for position, binding := range canonicalBindings {
			other := ""
			if position < len(resolved[index]) {
				other = resolved[index][position]
			}
			if !sameBinding(binding, other, copy.file == canonical.file, ownFileKey) {
				return nil
			}
		}
		if len(resolved[index]) != len(canonicalBindings) {
			return nil
		}
		edits, ok := r.rewriteCopy(copy, canonical)
		if !ok {
			return r.shareSiblingHelper(sites, typeChecker)
		}
		addEdits(copy.file, edits)
	}
	line := scanner.GetECMALineOfPosition(canonical.source, start(canonical.fn.Name())) + 1
	targets := make([]sitefix.Target, len(files))
	for index, file := range files {
		targets[index] = sitefix.Target{File: file, Edits: editsByFile[file]}
	}
	return &sitefix.Result{
		Targets: targets,
		Note:    "Keeps " + canonical.file + ":" + strconv.Itoa(line) + " as the one implementation; the other copies now call it.",
	}
}

// sameBinding: the copy's name resolves where the kept implementation's does. A copy elsewhere may import the
// canonical file's own top-level name.
func sameBinding(binding string, other string, sameFile bool, ownFileKey string) bool {
	if binding == "" || other == "" {
		return false
	}
	if binding == other {
		return sameFile || !strings.HasPrefix(binding, "file:")
	}
	return strings.HasPrefix(binding, ownFileKey) && other == "import:"+binding[len("file:"):]
}
