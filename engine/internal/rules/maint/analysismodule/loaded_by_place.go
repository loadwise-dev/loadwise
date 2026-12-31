package analysismodule

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	startsItselfReason = "This file exports nothing that an import could use. It runs or declares global names when a page, a command or a tool loads it. Check for that before removing it."
	runsItselfReason   = "Loading this file calls the function that it declares, so it is a program that is started by its path. Check for a command that runs it before removing it."
	samePlaceReason    = "Nearly every file with the same place in the project is never imported either, so something may load them by folder or name. Check that before removing it."
	commentReason      = "A comment in this file says what loads it or why it is kept, and that is outside the imports of this project. Check that the comment is still true before removing it."
	exampleReason      = "The name of this file says that it is an example for others to copy, so no import of it is expected."
	nitroReason        = "Nitro or Nuxt loads what this folder defines by its path, so no import of this file is expected."
	documentReason     = "This file holds a GraphQL document, and this project generates code from such documents without importing them. Check the generator before removing it."
)

// minimumPlaceGroup is how many files have to share a place before their being unused says more about how they are
// loaded than about each of them.
const minimumPlaceGroup = 5

// explainLoadedByPlace gives context to unused files that show by themselves, or by the files with the same place, that
// an import is not how they are used.
func explainLoadedByPlace(project scannedProject, inventory []string, findings []*rule.Finding) {
	var open []*rule.Finding
	var unreferenced []string
	for _, finding := range findings {
		if finding.RuleID() != "unreferenced-file" {
			continue
		}
		unreferenced = append(unreferenced, finding.File())
		if finding.String("contextualReason") == "" {
			open = append(open, finding)
		}
	}
	if len(open) == 0 {
		return
	}
	places, copies := placesLoadedByName(inventory, unreferenced), usedCopiesOf(inventory, unreferenced)
	documents := sync.OnceValue(func() generatorDocuments { return readGeneratorDocuments(project, inventory) })
	reasons, offered := make([]string, len(open)), make([][]string, len(open))
	parallel.For(len(open), project.host.WorkerLimit, func(index int) {
		file := open[index].File()
		source := project.parseScript(file)
		if source == nil || len(source.Statements.Nodes) == 0 {
			return
		}
		switch {
		case exampleName.MatchString(nodepath.Posix.Basename(file)):
			reasons[index] = exampleReason
		case nitroFolder.MatchString(file) && nitroHandler.MatchString(source.Text()):
			reasons[index] = nitroReason
		case saysWhatLoadsIt(source.Text()):
			reasons[index] = commentReason
		case !offersExports(source):
			if startsItself(source) && (definesTests(source) || !(importsSibling(source) && copies.hasUsed(file))) {
				reasons[index] = startsItselfReason
			} else if slices.ContainsFunc(placesOf(file), func(place string) bool { return places[place] && !isFolder(place) }) {
				reasons[index] = samePlaceReason
			}
		case callsItsOwnFunction(source):
			reasons[index] = runsItselfReason
		case offersOnlyDocuments(source) && documents().cover(file):
			reasons[index] = documentReason
		case slices.ContainsFunc(placesOf(file), func(place string) bool { return places[place] }) && canBeLoadedByName(source):
			offered[index] = exportedNames(source)
		}
	})
	expected := namesOfPlaces(open, offered)
	for index, finding := range open {
		if offered[index] != nil && slices.ContainsFunc(placesOf(finding.File()), func(place string) bool {
			return places[place] && (!isFolder(place) || pluginFolder.MatchString(place) || slices.ContainsFunc(offered[index], func(name string) bool { return expected[place][name] }))
		}) {
			reasons[index] = samePlaceReason
		}
		if reasons[index] != "" {
			hideUnused(finding, reasons[index])
		}
	}
}

var (
	exampleName  = regexp.MustCompile(`(?i)[._-](?:example|sample|template)\.[cm]?[jt]sx?$`)
	nitroFolder  = regexp.MustCompile(`(?:^|/)(?:server/(?:api|routes|tasks)|middleware|plugins)/`)
	nitroHandler = regexp.MustCompile(`(?m)^export default (?:define(?:Cached)?EventHandler|(?:cachedE|e)ventHandler|defineNitroPlugin|defineTask|defineNuxtPlugin|defineNuxtRouteMiddleware)\b`)
)

// offersOnlyDocuments is whether every value that the module exports holds a query. A component that also holds one is
// unused as a component.
func offersOnlyDocuments(source *ast.SourceFile) bool {
	found := false
	documents := map[string]bool{}
	for _, statement := range source.Statements.Nodes {
		if ast.IsExportAssignment(statement) && ast.IsIdentifier(statement.Expression()) && documents[statement.Expression().Text()] {
			continue
		}
		if ast.IsExportAssignment(statement) && isDocumentCall(statement.Expression()) {
			found = true
			continue
		}
		if ast.IsExportAssignment(statement) || ast.IsClassDeclaration(statement) || ast.IsFunctionDeclaration(statement) {
			return false
		}
		if holdsDocument(statement) {
			found = true
			for _, name := range declaredNames(statement) {
				documents[name] = true
			}
		}
		if tsx.HasModifier(statement, ast.KindExportKeyword) && ast.IsVariableStatement(statement) && !holdsDocument(statement) {
			return false
		}
	}
	return found
}

var documentGenerator = regexp.MustCompile(`(?:^|/)\.?(?:(?:graphql|gql)[._-]?)?code[._-]?gen(?:erator)?[\w.-]*\.(?:[cm]?[jt]s|ya?ml|json)$`)

// pluginFolder holds what a host loads by the names in its configuration, each with the hooks that it wants.
var pluginFolder = regexp.MustCompile(`(?:^|/)plugins/(?:[^/]+/)?\*$`)

func isFolder(place string) bool { return strings.HasSuffix(place, "/*") }

// placeNames counts the files of a place, their folders and the names that they export.
type placeNames struct {
	files   int
	folders map[string]bool
	exports map[string]int
}

func (names *placeNames) add(file string, exported []string) {
	names.files++
	names.folders[nodepath.Posix.Dirname(file)] = true
	for _, name := range exported {
		names.exports[name]++
	}
}

// shared are the names that at least four of five files have in common.
func (names *placeNames) shared(place string) map[string]bool {
	shared := map[string]bool{}
	for name, count := range names.exports {
		// Any module can have a default export, so it only counts where the name of the folder says that something loads
		// it, or where the same layout repeats over several folders, such as api/*/services/*.
		if name != "default" || defaultFolder.MatchString(place) || len(names.folders) > 1 {
			shared[name] = count*5 >= names.files*4
		}
	}
	return shared
}

// namesOfPlaces are the export names that the files of each folder share. A loader that takes whatever the folder holds
// needs such a name, so files that each export their own are simply unused.
func namesOfPlaces(open []*rule.Finding, offered [][]string) map[string]map[string]bool {
	places := map[string]*placeNames{}
	for index, finding := range open {
		if offered[index] == nil {
			continue
		}
		for _, place := range placesOf(finding.File()) {
			if places[place] == nil {
				places[place] = &placeNames{folders: map[string]bool{}, exports: map[string]int{}}
			}
			places[place].add(finding.File(), offered[index])
		}
	}
	shared := make(map[string]map[string]bool, len(places))
	for place, names := range places {
		shared[place] = names.shared(place)
	}
	return shared
}

// The folders whose files a platform or a loop usually takes by their default export.
var defaultFolder = regexp.MustCompile(`(?i)(?:^|/)(?:lambdas?|functions|handlers|api|jobs|crons?|commands|migrations|seeds|tasks|events|workers|plugins|routes|middlewares?|initializers|app/helpers)/\*$`)

// exportedNames are the names a module offers, each once. What it assigns to module.exports is its default.
func exportedNames(source *ast.SourceFile) []string {
	names := []string{}
	add := func(name string) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, statement := range source.Statements.Nodes {
		for _, exported := range declaredExports(statement) {
			add(exported.name)
		}
		if ast.IsExportAssignment(statement) {
			add("default")
		}
		for _, specifier := range exportSpecifiers(statement) {
			add(specifier.Name().Text())
		}
	}
	for _, match := range commonJSExport.FindAllStringSubmatch(source.Text(), -1) {
		if match[1] == "" {
			add("default")
		} else {
			add(match[1])
		}
	}
	return names
}

// exportSpecifiers are the entries of `export { one, two }`.
func exportSpecifiers(statement *ast.Node) []*ast.Node {
	if !ast.IsExportDeclaration(statement) {
		return nil
	}
	clause := statement.AsExportDeclaration().ExportClause
	if clause == nil || !ast.IsNamedExports(clause) {
		return nil
	}
	return clause.Elements()
}

var commonJSExport = regexp.MustCompile(`(?m)(?:^|[\s;,(])(?:module\.exports\s*=[^=]|(?:module\.)?exports\.(\w+)\s*=[^=]|define\s*\()`)

// placesOf are the groups a file belongs to: its folder, the files with its name in the folders beside its own or one
// level further, and the folders with the name of its own one level apart, such as api/*/services.
func placesOf(file string) []string {
	folder, name := nodepath.Posix.Dirname(file), nodepath.Posix.Basename(file)
	places := []string{folder + "/*"}
	if folder == "." {
		return nil
	}
	parent := nodepath.Posix.Dirname(folder)
	places = append(places, parent+"/*/"+name)
	if parent != "." {
		above := nodepath.Posix.Dirname(parent)
		places = append(places, above+"/*/"+nodepath.Posix.Basename(folder)+"/*", above+"/*/*/"+name)
	}
	return places
}

// placesLoadedByName are the groups in which at least four of five scripts are never imported.
func placesLoadedByName(inventory []string, unreferenced []string) map[string]bool {
	unused, all := map[string]int{}, map[string]int{}
	for _, file := range unreferenced {
		for _, place := range placesOf(file) {
			unused[place]++
		}
	}
	maps.DeleteFunc(unused, func(_ string, count int) bool { return count < minimumPlaceGroup })
	if len(unused) == 0 {
		return nil
	}
	near := newPlaceFilter(unreferenced)
	for _, file := range inventory {
		if !near.mayHold(file) {
			continue
		}
		places := slices.DeleteFunc(placesOf(file), func(place string) bool { return unused[place] == 0 })
		if len(places) > 0 && isAnalyzableSource(file) && !besideProduct(file) {
			for _, place := range places {
				all[place]++
			}
		}
	}
	loaded := map[string]bool{}
	for place, count := range unused {
		if count*5 >= all[place]*4 {
			loaded[place] = true
		}
	}
	return loaded
}

// placeFilter holds the names and folders of some files. A file that shares neither with them is in none of their places,
// and most of a project is told apart by that without writing its places down.
type placeFilter struct{ names, folders, folderNames map[string]bool }

func newPlaceFilter(files []string) placeFilter {
	filter := placeFilter{names: map[string]bool{}, folders: map[string]bool{}, folderNames: map[string]bool{}}
	for _, file := range files {
		folder, name := splitPath(file)
		_, folderName := splitPath(folder)
		filter.folders[folder], filter.names[name], filter.folderNames[folderName] = true, true, true
	}
	return filter
}

func (filter placeFilter) mayHold(file string) bool {
	folder, name := splitPath(file)
	_, folderName := splitPath(folder)
	return filter.names[name] || filter.folders[folder] || filter.folderNames[folderName]
}

// splitPath splits a path at its last slash. A file at the root has the empty folder.
func splitPath(path string) (folder string, name string) {
	slash := strings.LastIndexByte(path, '/')
	return path[:max(slash, 0)], path[slash+1:]
}

// besideProduct is a test or a story, which no module imports whatever the rest of its folder is for.
func besideProduct(file string) bool {
	return isTestFile(file) || strings.Contains(file, ".stories.")
}

// offersExports is whether an import of the module could use anything of it.
func offersExports(source *ast.SourceFile) bool {
	for _, statement := range source.Statements.Nodes {
		if ast.IsExportDeclaration(statement) {
			clause := statement.AsExportDeclaration().ExportClause
			if clause == nil || !ast.IsNamedExports(clause) || len(clause.Elements()) > 0 {
				return true
			}
		} else if ast.IsExportAssignment(statement) || tsx.HasModifier(statement, ast.KindExportKeyword) {
			return true
		}
	}
	text := source.Text()
	if !strings.Contains(text, "exports") && !strings.Contains(text, "define") {
		return false
	}
	return maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		isCommonJS := ast.IsIdentifier(node) && node.Text() == "exports"
		isAMD := ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "define"
		if isCommonJS || isAMD {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// startsItself is whether loading a module without exports does something: it runs statements, loads others for their
// effect, or is a script or declaration whose names are global. A module that only declares names is dead.
func startsItself(source *ast.SourceFile) bool {
	isModule, declares := false, false
	for _, statement := range source.Statements.Nodes {
		declares = declares || !ast.IsExpressionStatement(statement)
		switch statement.Kind {
		case ast.KindImportDeclaration:
			if statement.ImportClause() == nil {
				return true
			}
			isModule = true
		case ast.KindExpressionStatement:
			if !ast.IsStringLiteral(statement.Expression()) {
				return true
			}
		case ast.KindModuleDeclaration, ast.KindIfStatement, ast.KindForStatement, ast.KindForInStatement, ast.KindForOfStatement,
			ast.KindWhileStatement, ast.KindDoStatement, ast.KindTryStatement, ast.KindSwitchStatement, ast.KindBlock:
			return true
		case ast.KindVariableStatement:
			if holdsDocument(statement) {
				return true
			}
			isModule = isModule || strings.Contains(tsx.Text(source, statement), "require(")
		case ast.KindFunctionDeclaration:
			// Edge platforms call a function with this name in a script that exports nothing.
			if name := statement.Name(); name != nil && name.Text() == "handler" {
				return true
			}
		case ast.KindExportDeclaration:
			isModule = true
		}
	}
	return declares && !isModule
}

// callsItsOwnFunction is whether the file ends in a call of a function that it declares, such as main().catch(report).
func callsItsOwnFunction(source *ast.SourceFile) bool {
	declared := map[string]bool{}
	for _, statement := range source.Statements.Nodes {
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil {
			declared[statement.Name().Text()] = true
		}
	}
	return len(declared) > 0 && slices.ContainsFunc(source.Statements.Nodes, func(statement *ast.Node) bool {
		if !ast.IsExpressionStatement(statement) {
			return false
		}
		called := statement.Expression()
		for ast.IsCallExpression(called) || ast.IsPropertyAccessExpression(called) || ast.IsAwaitExpression(called) || ast.IsVoidExpression(called) {
			called = called.Expression()
		}
		return ast.IsIdentifier(called) && declared[called.Text()]
	})
}

// commentedText is up to where a file still introduces itself.
const commentedText = 3000

// The comment names the kind of loader. "Entry point of the billing module" and "runs inside a transaction" do not.
var loaderComment = regexp.MustCompile(`(?im)^\s*(?://|/?\*).*\b(?:(?:worker|cli|script|webpack|rollup|vite|esbuild|lambda|function|platform|build|bundle|test|cron|docker|process) entry[ -]?point|entry[ -]?point (?:for|of|used by) (?:the |a )?(?:worker|cli|webpack|rollup|vite|esbuild|lambda|build|bundle|docker|process)|kept (?:for|because)\b.*\b(?:imports?|loads?|reads?|runs?|requires?)|(?:do not|don't) (?:remove|delete) (?:this|the) (?:file|script|module)|(?:runs?|run it) (?:only )?(?:with|via) [\x60"']?(?:node|npm|npx|yarn|pnpm|bun|deno|tsx|ts-node|cron|docker|k6))\b.*$`)

// saysWhatLoadsIt is whether a comment near the top names a use that no import shows. Compatibility with old imports is
// not one, since nothing imports the file any more.
func saysWhatLoadsIt(text string) bool {
	comment := loaderComment.FindString(text[:min(len(text), commentedText)])
	return comment != "" && !strings.Contains(strings.ToLower(comment), "compat")
}

// isDocumentCall is `gql(`query { … }`)`, the form that typed document generators read.
func isDocumentCall(expression *ast.Node) bool {
	if !ast.IsCallExpression(expression) || len(expression.Arguments()) != 1 {
		return false
	}
	callee := expression.Expression()
	text := expression.Arguments()[0]
	return ast.IsIdentifier(callee) && (callee.Text() == "gql" || callee.Text() == "graphql") &&
		(ast.IsNoSubstitutionTemplateLiteral(text) || ast.IsTemplateExpression(text))
}

// holdsDocument is a query in a tagged template or a document call, which a code generator reads from the file.
func holdsDocument(statement *ast.Node) bool {
	return maintanalysis.SearchNodes(statement, func(node *ast.Node) model.WalkStep {
		if isDocumentCall(node) {
			return model.WalkStepStop
		}
		if ast.IsTaggedTemplateExpression(node) {
			if tag := node.AsTaggedTemplateExpression().Tag; ast.IsIdentifier(tag) && (tag.Text() == "gql" || tag.Text() == "graphql") {
				return model.WalkStepStop
			}
		}
		return model.WalkStepContinue
	})
}

var siblingImport = regexp.MustCompile(`(?:\brequire\(|\bfrom|\bimport)\s*["']\.`)

func importsSibling(source *ast.SourceFile) bool { return siblingImport.MatchString(source.Text()) }

// definesTests is whether a runner starts the file. A test often has the name of the file that it tests, without being a
// copy of it.
func definesTests(source *ast.SourceFile) bool {
	return slices.ContainsFunc(source.Statements.Nodes, func(statement *ast.Node) bool {
		if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.Expression()) {
			return false
		}
		called := statement.Expression().Expression()
		return ast.IsIdentifier(called) && testDefinition.MatchString(called.Text())
	})
}

var testDefinition = regexp.MustCompile(`^(?:describe|it|test|suite)$`)

// usedCopies holds the files in use by the name of their folder and their own.
type usedCopies map[string]bool

func usedCopiesOf(inventory, unreferenced []string) usedCopies {
	unused := make(map[string]bool, len(unreferenced))
	for _, file := range unreferenced {
		unused[file] = true
	}
	copies := usedCopies{}
	for _, file := range inventory {
		if !unused[file] {
			copies[folderAndName(file)] = true
		}
	}
	return copies
}

// hasUsed is whether a file with the same name in a folder of the same name is in use: then this one is what a move
// left behind. Every folder can have an index, so its name says nothing.
func (copies usedCopies) hasUsed(file string) bool {
	return strings.Contains(file, "/") && !strings.HasPrefix(nodepath.Posix.Basename(file), "index.") && copies[folderAndName(file)]
}

func folderAndName(file string) string {
	folder, _ := splitPath(file)
	above, _ := splitPath(folder)
	return strings.TrimPrefix(file[len(above):], "/")
}

// canBeLoadedByName is whether the module has something at run time that a loader could take: not only types, and not
// only the names of the files beside it. Components are left out, because unused ones often fill a whole folder of a kit.
func canBeLoadedByName(source *ast.SourceFile) bool {
	hasValue := slices.ContainsFunc(source.Statements.Nodes, func(statement *ast.Node) bool {
		switch statement.Kind {
		case ast.KindImportDeclaration, ast.KindExportDeclaration, ast.KindInterfaceDeclaration, ast.KindTypeAliasDeclaration:
			return false
		}
		return true
	})
	return hasValue && !holdsMarkup(source)
}

func holdsMarkup(source *ast.SourceFile) bool {
	return maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		if ast.IsJsxOpeningLikeElement(node) || ast.IsJsxFragment(node) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}
