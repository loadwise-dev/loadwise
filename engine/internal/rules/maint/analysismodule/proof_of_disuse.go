package analysismodule

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	unnamedExportReason = "This file exports nothing under a name that only it would use, so whatever loads files by their path or folder could use it without naming it. Check for that before removing it."
	runsOnLoadReason    = "Loading this file runs statements besides declaring its exports, so it may be started by its path. Check for a command that runs it before removing it."
	unusedFolderReason  = "This file has only a default export and no script in its folder is imported, so something may load the folder. Check that before removing it."
	deliberateReason    = "A comment says that this file passes on exports for callers outside this project. Check them before removing it."
)

// disuseProof is what shows that an unreferenced file is dead: the names that a user of it would have to write.
type disuseProof struct {
	finding *rule.Finding
	names   []string
	// use says where another file writes one of the names.
	use string
	// reason is why the file is not shown to be dead whatever other files write.
	reason string
	folder *folderUse
	// renamesDefault is a file that only gives the default export of another one its own name.
	renamesDefault bool
}

func (proof *disuseProof) addUse(file string, written writtenName) {
	if proof.use == "" && file != proof.finding.File() {
		proof.use = file + ":" + strconv.Itoa(written.line) + " uses the name `" + written.name +
			"` that this file exports and does not import it, so the file may be loaded another way. Check that use before removing it."
	}
}

// Parsing a file of this size takes as long as the rest of the search. Most are bundles that another file names.
const largeFileBytes = 256 << 10

// explainUnusedFiles gives each unused file that may be loaded without an import its reason.
func explainUnusedFiles(project scannedProject, inventory []string, usages []model.ModuleUsage, findings []*rule.Finding) {
	proofs := proofsOfDisuse(inventory, usages, findings)
	var small, large []*disuseProof
	for _, proof := range proofs {
		if info := project.fileSystem.Stat(platformJoin(project.root, proof.finding.File())); info != nil && info.Size() > largeFileBytes {
			large = append(large, proof)
		} else {
			small = append(small, proof)
		}
	}
	project.scripts = &rule.Memo[string, *ast.SourceFile]{}
	weighAll(project, small)
	documents := explainMentionedFiles(project, inventory, findings, small)
	explainLoadedByPlace(project, inventory, findings)
	large = slices.DeleteFunc(large, func(proof *disuseProof) bool { return proof.finding.String("contextualReason") != "" })
	weighAll(project, large)
	large = slices.DeleteFunc(large, func(proof *disuseProof) bool { return len(proof.names) == 0 })
	if len(large) > 0 {
		folders := make([]string, len(large))
		for index, proof := range large {
			folders[index] = nodepath.Posix.Dirname(proof.finding.File())
		}
		explainWrittenNames(project, documents.near(folders), large)
	}
	explainWithoutProof(proofs)
}

// weighAll finds what the files of the proofs export.
func weighAll(project scannedProject, proofs []*disuseProof) {
	parallel.For(len(proofs), project.host.WorkerLimit, func(index int) {
		proof := proofs[index]
		file := proof.finding.File()
		if source := project.parseScript(file); source != nil {
			proof.weigh(file, source)
		}
	})
}

// proofsOfDisuse has a proof to complete for each unused file without a reason.
func proofsOfDisuse(inventory []string, usages []model.ModuleUsage, findings []*rule.Finding) []*disuseProof {
	var proofs []*disuseProof
	for _, finding := range findings {
		if finding.RuleID() == "unreferenced-file" && finding.String("contextualReason") == "" {
			proofs = append(proofs, &disuseProof{finding: finding})
		}
	}
	if len(proofs) == 0 {
		return nil
	}
	folders := map[string]*folderUse{}
	for _, proof := range proofs {
		name := nodepath.Posix.Dirname(proof.finding.File())
		if folders[name] == nil {
			folders[name] = &folderUse{}
		}
		proof.folder = folders[name]
	}
	countImports(folders, inventory, usages)
	return proofs
}

// explainWithoutProof hides the unused files that only lack an import. Frameworks and hosts load files in more ways than
// can be listed, but all of them have to do without the name of an export. So a file is shown as dead when using it
// takes a name of its own and nothing writes that name, or when it holds only types or passes on other exports, which
// nothing but an import can use.
func explainWithoutProof(proofs []*disuseProof) {
	open := slices.DeleteFunc(slices.Clone(proofs), func(proof *disuseProof) bool { return proof.finding.String("contextualReason") != "" })
	for _, proof := range open {
		proof.folder.unused++
	}
	for _, proof := range open {
		reason := cmp.Or(proof.reason, proof.use)
		if proof.renamesDefault && proof.folder.unused >= fewUnusedFiles {
			// Several files that each rename a default export are the entries of something that takes the folder.
			reason = unusedFolderReason
		}
		if reason != "" {
			hideUnused(proof.finding, reason)
		}
	}
}

// weigh finds why the file is not shown to be dead, or the names that no other file may write.
func (proof *disuseProof) weigh(file string, source *ast.SourceFile) {
	if len(source.Statements.Nodes) == 0 || !offersExports(source) {
		return
	}
	if passesOnExports(source) {
		if deliberateBarrel.MatchString(source.Text()) {
			proof.reason = deliberateReason
		}
		proof.renamesDefault = proof.reason == "" && !isIndexFile(file) && ast.IsExportAssignment(source.Statements.Nodes[len(source.Statements.Nodes)-1])
		return
	}
	if holdsOnlyTypes(source) {
		return
	}
	proof.reason, proof.names = weighValues(file, source, *proof.folder)
}

// weighValues is weigh for a file that declares values.
func weighValues(file string, source *ast.SourceFile, folder folderUse) (string, []string) {
	component := holdsMarkup(source)
	if !component && runsOnLoad(source) {
		return runsOnLoadReason, nil
	}
	exported := ownExports(source)
	title := fileTitle(file)
	components := slices.DeleteFunc(slices.Concat(exported.named, exported.byDefault), func(name string) bool { return !isComponentName(name) })
	named := slices.DeleteFunc(exported.named, func(name string) bool {
		return !isOwnExport(name, title) || isIndexFile(file) && !hasSeveralWords(name) && !strings.EqualFold(name, title)
	})
	byDefault := slices.DeleteFunc(exported.byDefault, func(name string) bool { return !isOwnDefault(name, title) })
	if len(byDefault) == 0 && (component && exported.anonymousDefault || folder.inUse() && exported.defaultsToValue) && isDistinctiveName(title) {
		// The name of the file is what an import would call it.
		byDefault = append(byDefault, title, pascalCase(title))
	}
	if len(byDefault) == 0 && component && exported.anonymousDefault && title != strings.ToLower(title) && !hostFile.MatchString(title) {
		byDefault = append(byDefault, title)
	}
	switch {
	case len(named)+len(byDefault) == 0 && len(exported.named) == 0 && exported.defaultsToValue && folder.readByImports() && !hostFile.MatchString(title) && !isIndexFile(file):
		return "", nil
	case len(named)+len(byDefault) == 0 && component && len(components) > 0 && !isHostComponent(file, title):
		return "", components
	case len(named)+len(byDefault) == 0:
		return unnamedExportReason, nil
	case len(named) == 0 && !component && !folder.inUse() && exported.madeForHost:
		return unusedFolderReason, nil
	}
	return "", append(named, byDefault...)
}

// folderUse counts the scripts of a folder, those among them that another file imports, and those reported as unused.
type folderUse struct{ scripts, imported, unused int }

const (
	fewUnusedFiles = 3
	// A folder is read by imports when at least this many of its scripts are imported for each one that is not.
	importedForEachOther = 3
)

// inUse is whether a script of the folder is imported, or it holds a single script. A loader that takes a folder leaves
// none of its scripts to imports.
func (folder folderUse) inUse() bool { return folder.imported > 0 || folder.scripts == 1 }

// readByImports is whether imports reach nearly everything in the folder, so nothing else loads the rest by its path.
func (folder folderUse) readByImports() bool {
	return folder.imported > 0 && folder.imported >= importedForEachOther*(folder.scripts-folder.imported)
}

// countImports counts the scripts of the given folders. The other folders of the project are of no interest.
func countImports(folders map[string]*folderUse, inventory []string, usages []model.ModuleUsage) {
	// Only a counted script may count as imported. An imported component or data file would cancel out an unused script.
	unimported := map[string]bool{}
	for _, file := range inventory {
		if folder := folders[nodepath.Posix.Dirname(file)]; folder != nil && isAnalyzableSource(file) && !besideProduct(file) {
			folder.scripts++
			unimported[file] = true
		}
	}
	add := func(file string) {
		if unimported[file] {
			delete(unimported, file)
			folders[nodepath.Posix.Dirname(file)].imported++
		}
	}
	for _, usage := range usages {
		for _, moduleImport := range usage.Imports {
			add(moduleImport.To)
		}
		for _, reexport := range usage.Reexports {
			add(reexport.To)
		}
	}
}

var deliberateBarrel = regexp.MustCompile(`(?im)^\s*(?://|/?\*).*\b(?:external(?:ly)?|consumers?|do not import|shared with|don't import|public (?:api|interface|entry)|shim|(?:entry|import) ?points?)\b`)

// passesOnExports is whether the module only re-exports what others declare.
func passesOnExports(source *ast.SourceFile) bool {
	passes := false
	for _, statement := range source.Statements.Nodes {
		switch {
		case ast.IsImportDeclaration(statement), ast.IsExpressionStatement(statement) && ast.IsStringLiteral(statement.Expression()):
			// The string is a directive such as 'use client'.
		case ast.IsExportAssignment(statement) && ast.IsIdentifier(statement.Expression()):
			passes = true
		case ast.IsExportDeclaration(statement):
			passes = true
		default:
			return false
		}
	}
	return passes
}

func holdsOnlyTypes(source *ast.SourceFile) bool {
	return !slices.ContainsFunc(source.Statements.Nodes, func(statement *ast.Node) bool {
		switch statement.Kind {
		case ast.KindImportDeclaration, ast.KindExportDeclaration, ast.KindInterfaceDeclaration, ast.KindTypeAliasDeclaration:
			return false
		}
		return true
	})
}

// runsOnLoad is whether the module does more than prepare what it declares: it loops, waits, or calls something that it
// did not declare. A call on a declared value, such as router.get(…), completes that value.
func runsOnLoad(source *ast.SourceFile) bool {
	declared := map[string]bool{}
	for _, statement := range source.Statements.Nodes {
		for _, name := range declaredNames(statement) {
			declared[name] = true
		}
	}
	return slices.ContainsFunc(source.Statements.Nodes, func(statement *ast.Node) bool {
		switch statement.Kind {
		case ast.KindForStatement, ast.KindForInStatement, ast.KindForOfStatement, ast.KindWhileStatement, ast.KindDoStatement, ast.KindTryStatement:
			return true
		case ast.KindExpressionStatement:
			called := statement.Expression()
			if ast.IsAwaitExpression(called) {
				return true
			}
			if !ast.IsCallExpression(called) {
				return false
			}
			if preparesLibrary(called) || registersTestHook(called) {
				return false
			}
			for ast.IsCallExpression(called) || ast.IsPropertyAccessExpression(called) {
				called = called.Expression()
			}
			return !ast.IsIdentifier(called) || !declared[called.Text()] && called.Text() != "define" && called.Text() != "Object"
		}
		return false
	})
}

// preparesLibrary is a call such as dayjs.extend(duration) or require('./polyfill'), which a module makes for itself.
func preparesLibrary(call *ast.Node) bool {
	called := call.Expression()
	if ast.IsPropertyAccessExpression(called) {
		name := called.Name().Text()
		return name == "use" || name == "extend"
	}
	return ast.IsIdentifier(called) && called.Text() == "require"
}

var testHook = regexp.MustCompile(`^(?:before|after)(?:Each|All)$`)

// registersTestHook is a call such as afterEach(reset). Only a running test has these functions, so a file that calls
// one is no program that a command starts by its path.
func registersTestHook(call *ast.Node) bool {
	return ast.IsIdentifier(call.Expression()) && testHook.MatchString(call.Expression().Text())
}

// declaredNames are the names a statement declares at the top of a module.
func declaredNames(statement *ast.Node) []string {
	if ast.IsVariableStatement(statement) {
		var names []string
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if name := declaration.Name(); ast.IsIdentifier(name) {
				names = append(names, name.Text())
			}
		}
		return names
	}
	if ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement) || ast.IsEnumDeclaration(statement) {
		if name := statement.Name(); name != nil {
			return []string{name.Text()}
		}
	}
	return nil
}

// moduleExports are the names of a module's exports, and the names that its default export has in the module.
type moduleExports struct {
	named, byDefault []string
	anonymousDefault bool
	// defaultsToValue is an unnamed default export of an ES module that is not a call on a base class, such as
	// Model.extend(…), which registers with a framework.
	defaultsToValue bool
	// madeForHost is a default export that a framework's class or function made, or that takes what a host passes.
	madeForHost bool
}

func ownExports(source *ast.SourceFile) moduleExports {
	var exports moduleExports
	declared, declaredFor := map[string]bool{}, map[string]bool{}
	for _, statement := range source.Statements.Nodes {
		for _, name := range declaredNames(statement) {
			declared[name] = true
			declaredFor[name] = isMadeForHost(statement)
		}
	}
	for _, statement := range source.Statements.Nodes {
		switch {
		case ast.IsExportAssignment(statement):
			value := statement.Expression()
			exports.addDefault(value, declared)
			exports.defaultsToValue = !ast.IsCallExpression(value) || ast.IsIdentifier(value.Expression()) && !wrapsFunction(value)
			exports.madeForHost = exports.madeForHost || ast.IsCallExpression(value)
		case ast.IsExportDeclaration(statement):
			for _, specifier := range exportSpecifiers(statement) {
				if name := specifier.Name().Text(); name != "default" {
					exports.named = append(exports.named, name)
				} else {
					exports.byDefault = append(exports.byDefault, specifier.PropertyNameOrName().Text())
				}
			}
		case tsx.HasModifier(statement, ast.KindDefaultKeyword):
			names := declaredNames(statement)
			exports.byDefault = append(exports.byDefault, names...)
			exports.anonymousDefault = exports.anonymousDefault || len(names) == 0
			exports.defaultsToValue = ast.IsFunctionDeclaration(statement)
		case ast.IsExpressionStatement(statement):
			exports.addCommonJS(statement.Expression(), declared)
		default:
			if ast.IsInterfaceDeclaration(statement) || ast.IsTypeAliasDeclaration(statement) {
				// Only an import can use a type.
				continue
			}
			for _, exported := range declaredExports(statement) {
				exports.named = append(exports.named, exported.name)
			}
		}
	}
	exports.madeForHost = exports.madeForHost || slices.ContainsFunc(exports.byDefault, func(name string) bool { return declaredFor[name] })
	return exports
}

// wrapsFunction is a call such as plugin(async app => …), which turns a function into something for a host. One that
// combines several values, such as createSelector(getOrders, orders => …), makes a value for other modules.
func wrapsFunction(call *ast.Node) bool {
	functions := 0
	for _, argument := range call.Arguments() {
		if ast.IsArrowFunction(argument) || ast.IsFunctionExpression(argument) {
			functions++
		}
	}
	return functions == 1 && !ast.IsIdentifier(call.Arguments()[0]) && !ast.IsCallExpression(call.Arguments()[0])
}

// What servers and job runners pass to the functions they load.
var hostParameter = regexp.MustCompile(`^_?(?:req|request|ctx|context|event|app|server|fastify|router|job|knex|program|api)$`)

// isMadeForHost is whether a declaration is a class, the result of a call, or a function that takes what a host passes.
func isMadeForHost(statement *ast.Node) bool {
	if ast.IsClassDeclaration(statement) {
		return true
	}
	declared := statement
	if ast.IsVariableStatement(statement) {
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		declared = declarations[0].Initializer()
		if declared == nil {
			return false
		}
		declared = ast.SkipOuterExpressions(declared, ast.OEKAll)
	}
	if ast.IsCallExpression(declared) {
		return true
	}
	if !ast.IsFunctionDeclaration(declared) && !ast.IsFunctionExpression(declared) && !ast.IsArrowFunction(declared) {
		return false
	}
	return slices.ContainsFunc(declared.Parameters(), func(parameter *ast.Node) bool {
		return ast.IsIdentifier(parameter.Name()) && hostParameter.MatchString(parameter.Name().Text())
	})
}

// addDefault adds the declared names that a default export is made of, as in `export default connect(state)(Orders)`.
func (exports *moduleExports) addDefault(value *ast.Node, declared map[string]bool) {
	before := len(exports.byDefault)
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		switch {
		case ast.IsIdentifier(node) && declared[node.Text()]:
			exports.byDefault = append(exports.byDefault, node.Text())
		case ast.IsCallExpression(node):
			for _, argument := range node.Arguments() {
				visit(argument)
			}
		}
	}
	visit(value)
	exports.anonymousDefault = exports.anonymousDefault || len(exports.byDefault) == before
}

// addCommonJS adds what `exports.name = …` and `module.exports = …` offer. The keys of an exported object are names.
func (exports *moduleExports) addCommonJS(node *ast.Node, declared map[string]bool) {
	if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	target, value := node.AsBinaryExpression().Left, node.AsBinaryExpression().Right
	if !ast.IsPropertyAccessExpression(target) {
		return
	}
	owner, name := target.Expression(), target.Name().Text()
	if isModuleExports(owner) || ast.IsIdentifier(owner) && owner.Text() == "exports" {
		exports.named = append(exports.named, name)
		return
	}
	if !isModuleExports(target) {
		return
	}
	if !ast.IsObjectLiteralExpression(value) {
		exports.addDefault(value, declared)
		exports.defaultsToValue = !ast.IsCallExpression(value)
		return
	}
	for _, property := range value.Properties() {
		// A key with a value written in place is a setting. One that names a declaration is an export.
		if ast.IsShorthandPropertyAssignment(property) || ast.IsMethodDeclaration(property) ||
			ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Initializer()) && declared[property.Initializer().Text()] {
			if key := property.Name(); key != nil && ast.IsIdentifier(key) {
				exports.named = append(exports.named, key.Text())
			}
		}
	}
}

func isModuleExports(node *ast.Node) bool {
	return ast.IsPropertyAccessExpression(node) && node.Name().Text() == "exports" &&
		ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "module"
}

// fileTitle is the name of a file without its extension, or of its folder for an index file.
func fileTitle(file string) string {
	base := nodepath.Posix.Basename(file)
	if stem := strings.TrimSuffix(base, nodepath.Posix.Extname(base)); stem != "index" {
		return stem
	}
	return nodepath.Posix.Basename(nodepath.Posix.Dirname(file))
}

const ownNameLength = 6

// The names that frameworks, test runners and hosts look for in any module.
var hostName = regexp.MustCompile(`^(?:get(?:Server|Static|Initial)(?:Side)?(?:Props|Paths)|generate(?:Metadata|StaticParams|Viewport|ImageMetadata|Sitemaps)|unstable_\w+|on[A-Z]\w*|(?:global|before|after)(?:Setup|Teardown|All|Each)|typeDefs|typeResolvers|clientLoader|clientAction|shouldRevalidate|ErrorBoundary|HydrateFallback|nextConfig|maxDuration|dynamicParams|fetchCache|preferredRegion|contentType|argTypes|` +
	`action|activate|alias|aliases|args|async|bail|body|builder|capture|command|component|Component|config|getters|mutations|actions|namespaced|configuration|content|data|deactivate|Default|dependencies|deps|desc|describe|description|destroy|down|dynamic|enabled|env|examples|exec|execute|fields|filter|get|GET|DELETE|HEAD|OPTIONS|PATCH|POST|PUT|handle|handler|headers|help|hooks|id|index|info|init|install|issues|journey|key|kind|label|layout|Layout|links|loader|main|matcher|meta|metadata|method|middleware|migrate|mode|model|module|mount|name|options|order|Page|params|path|plugin|Preview|prefix|priority|process|program|props|provider|query|register|render|resolver|resolvers|revalidate|route|router|routes|rule|rules|run|runtime|schedule|schema|seed|server|service|settings|setup|size|spec|start|state|stop|store|Story|subscribe|tags|task|teardown|template|test|title|type|types|unmount|up|update|usage|use|validate|version|viewport)$`)

// Files with these names are what a tool or a host starts from.
var hostFile = regexp.MustCompile(`(?i)^(?:index|main|app|server|client|config|html|document|entry|setup|worker|plugin|preload|background|cli|routes?|page|layout|template|theme|middleware|generators?|head|setupProxy|setupTests|.*-loader)$`)

// The files that frameworks take by these names, whatever component they hold, and the folders where they take any file
// or one called layout or page. Elsewhere such a component needs an import or a tag, like any other.
var (
	componentEntry  = regexp.MustCompile(`(?i)^(?:app|main|html|document|client|server|entry|head|preload|background)$`)
	frameworkFolder = regexp.MustCompile(`(?:^|/)(?:app|pages|routes|layouts|templates|theme)/`)
)

func isHostComponent(file string, title string) bool {
	return componentEntry.MatchString(title) || frameworkFolder.MatchString(file)
}

// isComponentName: JSX takes a tag for a component when its name starts with a capital.
func isComponentName(name string) bool {
	return name != "" && name[0] >= 'A' && name[0] <= 'Z' && strings.ToUpper(name) != name
}

func hasSeveralWords(name string) bool {
	return len(name) >= ownNameLength && (componentWord.MatchString(name) || strings.Contains(strings.Trim(name, "_"), "_"))
}

// isOwnExport is whether whoever uses the export has to know this module: nothing asks any module for such a name.
func isOwnExport(name string, title string) bool {
	return !hostName.MatchString(name) && (hasSeveralWords(name) || !hostFile.MatchString(title))
}

// isIndexFile: an index often starts something, so a single word it exports has to be the name of its folder.
func isIndexFile(file string) bool { return strings.HasPrefix(nodepath.Posix.Basename(file), "index.") }

// isOwnDefault is whether the name of a default export says which module it is from. An import does not need that name,
// so it has to have several words or say what the file is called.
func isOwnDefault(name string, title string) bool {
	if hostName.MatchString(name) || hostFile.MatchString(title) && !hasSeveralWords(name) {
		return false
	}
	return hasSeveralWords(name) || len(name) > 1 && strings.Contains(strings.ToLower(joinedWords.Replace(title)), strings.ToLower(joinedWords.Replace(name)))
}

var joinedWords = strings.NewReplacer("-", "", "_", "", ".", "")
