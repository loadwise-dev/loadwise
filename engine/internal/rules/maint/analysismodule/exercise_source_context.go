// Port of lib/maintainability/analysis/exercise-source-context.ts.
package analysismodule

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/rootunused"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/architecture"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/maintanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var (
	quotedExplanation    = jsre.MustCompile(`^([ ]+)explanation:[ ]*"(?:\\[^\r\n]|[^"\\])*"(?=[ \t]*(?:#.*)?\r?$)`, "gm")
	plainContinuation    = jsre.MustCompile(`(\r?\n)([A-Za-z][^\r\n]*)`, "g")
	colonThenBlank       = jsre.MustCompile(`:[ \t]`, "")
	npmPackageName       = jsre.MustCompile(`^(?:@[a-z0-9-]+\/)?[a-z0-9][a-z0-9._-]*$`, "")
	scriptsFolder        = jsre.MustCompile(`(?:^|\/)scripts\/`, "")
	leadingCurrentFolder = jsre.MustCompile(`^\.\/`, "")
	trailingSlash        = jsre.MustCompile(`\/$`, "")
)

// filesystemModules is the TS Set of module names, in its insertion order.
var filesystemModules = []string{"fs", "node:fs"}

const exerciseReason = "Documented exercise variants account for this duplicate group."

// exerciseEvidence is what the scan knows when it asks whether duplicates are documented exercise variants.
type exerciseEvidence struct {
	root         string
	inventory    []string
	sourceFiles  []string
	facts        *jskit.Map[string, model.SourceFacts]
	usages       []model.ModuleUsage
	declarations []model.DeclarationUsage
	entryPoints  model.EntryPoints
	skipped      []model.SkippedFile
}

// memberCall returns nil for undefined.
func memberCall(expression *ast.Node, owner *ast.Node, method string) *ast.Node {
	if !ast.IsCallExpression(expression) {
		return nil
	}
	callee := tsx.Unreparse(expression.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver, name := callee.Expression(), callee.Name()
	if ast.IsIdentifier(receiver) && receiver.Text() == owner.Text() && name.Text() == method {
		return expression
	}
	return nil
}

// nodeImport takes exported "" for the omitted argument; returns nil for undefined.
func nodeImport(source *ast.SourceFile, module string, exported string, allowNamespace bool) *ast.Node {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.AsImportDeclaration().ModuleSpecifier) {
			continue
		}
		clause := statement.AsImportDeclaration().ImportClause
		if statement.AsImportDeclaration().ModuleSpecifier.Text() != module || clause == nil || clause.IsTypeOnly() {
			continue
		}
		bindings := clause.AsImportClause().NamedBindings
		if exported == "" && clause.Name() != nil {
			return clause.Name()
		}
		if allowNamespace && bindings != nil && ast.IsNamespaceImport(bindings) {
			return bindings.Name()
		}
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, item := range bindings.AsNamedImports().Elements.Nodes {
			if !item.IsTypeOnly() && item.PropertyNameOrName().Text() == exported {
				return item.Name()
			}
		}
	}
	return nil
}

func isUtf8(encoding *ast.Node) bool {
	if !ast.IsStringLiteralLike(encoding) {
		return false
	}
	text := jskit.ToLowerCase(encoding.Text())
	return text == "utf8" || text == "utf-8"
}

// readsText returns nil for undefined.
func readsText(call *ast.Node, fsBinding *ast.Node) *ast.Node {
	arguments := tsx.Arguments(call)
	direct := memberCall(call, fsBinding, "readFileSync")
	if direct != nil && len(tsx.Arguments(direct)) == 2 && isUtf8(tsx.Arguments(direct)[1]) {
		return direct
	}
	if len(arguments) > 0 && !(len(arguments) == 1 && isUtf8(arguments[0])) {
		return nil
	}
	receiver := memberCallReceiver(call, "toString")
	if receiver == nil {
		return nil
	}
	buffer := memberCall(receiver, fsBinding, "readFileSync")
	if buffer != nil && len(tsx.Arguments(buffer)) == 1 {
		return buffer
	}
	return nil
}

// withoutFolderDecoration is `text.replace(/^\.\//, ”).replace(/\/$/, ”)`.
func withoutFolderDecoration(text string) string {
	return trailingSlash.Replace(leadingCurrentFolder.Replace(text, func(*jsre.Match) string { return "" }), func(*jsre.Match) string { return "" })
}

func collectsAsText(call *ast.Node, fsBinding *ast.Node, item *ast.Node, directory string) bool {
	filesystemRead := readsText(call, fsBinding)
	if filesystemRead == nil {
		return false
	}
	file := tsx.Arguments(filesystemRead)[0]
	if !ast.IsTemplateExpression(file) {
		return false
	}
	template := file.AsTemplateExpression()
	if template.Head.Text() != "" || len(template.TemplateSpans.Nodes) != 2 {
		return false
	}
	folder, name := template.TemplateSpans.Nodes[0].AsTemplateSpan(), template.TemplateSpans.Nodes[1].AsTemplateSpan()
	location := architecture.ResolvedPath(folder.Expression)
	return ast.IsStringLiteralLike(location) &&
		withoutFolderDecoration(location.Text()) == directory &&
		folder.Literal.Text() == "/" &&
		ast.IsIdentifier(name.Expression) &&
		name.Expression.Text() == item.Text() &&
		name.Literal.Text() == ""
}

// memberCallReceiver returns nil for undefined.
func memberCallReceiver(call *ast.Node, method string) *ast.Node {
	callee := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == method {
		return callee.Expression()
	}
	return nil
}

func enumeratesFolder(loop *ast.Node, fsBinding *ast.Node, directory string) bool {
	enumeration := memberCall(architecture.ResolvedPath(loop.Expression()), fsBinding, "readdirSync")
	if enumeration == nil || len(tsx.Arguments(enumeration)) != 1 {
		return false
	}
	location := architecture.ResolvedPath(tsx.Arguments(enumeration)[0])
	return ast.IsStringLiteralLike(location) && withoutFolderDecoration(location.Text()) == directory
}

// loopItem returns nil for undefined.
func loopItem(loop *ast.Node) *ast.Node {
	initializer := loop.Initializer()
	if !ast.IsVariableDeclarationList(initializer) {
		return nil
	}
	declarations := initializer.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return nil
	}
	declaration := declarations[0]
	if coresyntaxast.IsConstDeclaration(declaration) && ast.IsIdentifier(declaration.Name()) {
		return declaration.Name()
	}
	return nil
}

// filesystemImport returns nil for undefined.
func filesystemImport(source *ast.SourceFile) *ast.Node {
	for _, module := range filesystemModules {
		if binding := nodeImport(source, module, "", true); binding != nil {
			return binding
		}
	}
	return nil
}

// enclosingReader returns nil for undefined.
func enclosingReader(loop *ast.Node) *ast.Node {
	for owner := loop.Parent; owner != nil; owner = owner.Parent {
		if ast.IsFunctionLike(owner) {
			return owner
		}
	}
	return nil
}

// readerName returns ok=false for undefined.
func readerName(owner *ast.Node) (string, bool) {
	if ast.IsFunctionDeclaration(owner) && ast.IsSourceFile(owner.Parent) {
		if maintanalysis.HasModifier(owner, ast.KindExportKeyword) && owner.Name() != nil {
			return owner.Name().Text(), true
		}
	} else if ast.IsArrowFunction(owner) && ast.IsVariableDeclaration(owner.Parent) {
		declaration := owner.Parent
		statement := declaration.Parent.Parent
		if !ast.IsVariableStatement(statement) || !ast.IsSourceFile(statement.Parent) {
			return "", false
		}
		if !coresyntaxast.IsConstDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
			return "", false
		}
		if maintanalysis.HasModifier(statement, ast.KindExportKeyword) {
			return declaration.Name().Text(), true
		}
	}
	return "", false
}

func parameterIsUnshadowed(owner *ast.Node, use *ast.Node) bool {
	var parameter *ast.Node
	for _, candidate := range tsx.Parameters(owner) {
		name := candidate.Name()
		if ast.IsIdentifier(name) && name.Text() == use.Text() && candidate.Initializer() == nil &&
			candidate.AsParameterDeclaration().DotDotDotToken == nil {
			parameter = candidate
			break
		}
	}
	if parameter == nil {
		return false
	}
	shadowed := false
	maintanalysis.WalkNodes(owner, func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == use.Text() && node != parameter.Name() && architecture.IntroducesBinding(node) {
			shadowed = true
		}
	})
	return !shadowed
}

// prefixGuard returns ok=false for undefined.
func prefixGuard(condition *ast.Node, item *ast.Node, owner *ast.Node) (string, bool) {
	match := memberCall(outerExpression(condition), item, "startsWith")
	if match == nil || len(tsx.Arguments(match)) != 1 {
		return "", false
	}
	prefix := tsx.Arguments(match)[0]
	if ast.IsStringLiteralLike(prefix) {
		return prefix.Text(), true
	}
	// A caller-selected lesson key can select any manifest stem, followed by the variant separator.
	if !ast.IsTemplateExpression(prefix) {
		return "", false
	}
	template := prefix.AsTemplateExpression()
	if template.Head.Text() != "" || len(template.TemplateSpans.Nodes) != 1 {
		return "", false
	}
	span := template.TemplateSpans.Nodes[0].AsTemplateSpan()
	if span.Literal.Text() == "_" && ast.IsIdentifier(span.Expression) && parameterIsUnshadowed(owner, span.Expression) {
		return "", true
	}
	return "", false
}

// applicablePrefix returns ok=false for undefined.
func applicablePrefix(call *ast.Node, loop *ast.Node, item *ast.Node, owner *ast.Node) (string, bool) {
	prefix := ""
	for branch := call; branch != loop; branch = branch.Parent {
		if ast.IsFunctionLike(branch) {
			return "", false
		}
		parent := branch.Parent
		if ast.IsIfStatement(parent) {
			data := parent.AsIfStatement()
			if data.ThenStatement != branch {
				return "", false
			}
			guard, found := prefixGuard(data.Expression, item, owner)
			if !found {
				return "", false
			}
			if strings.HasPrefix(guard, prefix) {
				prefix = guard
			} else if !strings.HasPrefix(prefix, guard) {
				return "", false
			}
		} else if ast.IsConditionalExpression(parent) || ast.IsSwitchStatement(parent) {
			return "", false
		}
	}
	return prefix, true
}

func directLoopRead(node *ast.Node, loop *ast.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if current == loop {
			return true
		}
		if ast.IsFunctionLike(current) {
			return false
		}
		if current.Parent != nil && ast.IsIfStatement(current.Parent) && current.Parent.AsIfStatement().ThenStatement == current {
			if outerExpression(current.Parent.AsIfStatement().Expression).Kind == ast.KindFalseKeyword {
				return false
			}
		}
	}
	return false
}

func textResultUsed(source *ast.SourceFile, call *ast.Node, loop *ast.Node) bool {
	parent := call.Parent
	if ast.IsCallExpression(parent) {
		for _, argument := range tsx.Arguments(parent) {
			if argument == call {
				return true
			}
		}
		return false
	}
	if !ast.IsVariableDeclaration(parent) || parent.Initializer() != call || !ast.IsIdentifier(parent.Name()) {
		return false
	}
	if !coresyntaxast.IsConstDeclaration(parent) {
		return false
	}
	statement := parent.Parent.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(statement.Parent) {
		return false
	}
	name := parent.Name().Text()
	used := false
	shadowed := false
	maintanalysis.WalkNodes(statement.Parent, func(node *ast.Node) {
		if !ast.IsIdentifier(node) || node.Text() != name || node == parent.Name() {
			return
		}
		if architecture.IntroducesBinding(node) {
			shadowed = true
		} else if tsx.Start(source, node) > parent.End() && directLoopRead(node, loop) {
			used = true
		}
	})
	return used && !shadowed
}

func readsDirectoryAsText(source *ast.SourceFile, directory string, imported *jskit.Set[string]) []string {
	fsBinding := filesystemImport(source)
	if fsBinding == nil {
		return []string{}
	}
	shadowedFs := false
	loops := []*ast.Node{}
	escaped := false
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if ast.IsForOfStatement(node) {
			loops = append(loops, node)
		}
		if !ast.IsIdentifier(node) {
			return
		}

		if node.Text() != fsBinding.Text() || node == fsBinding {
			return
		}
		if architecture.IntroducesBinding(node) {
			shadowedFs = true
		}
		access := node.Parent
		if !ast.IsPropertyAccessExpression(access) || access.Expression() != node {
			escaped = true
			return
		}
		if !ast.IsCallExpression(access.Parent) || access.Parent.Expression() != access {
			escaped = true
		}
	})
	if escaped || shadowedFs {
		return []string{}
	}
	allPrefixes := []string{}
	for _, loop := range loops {
		owner := enclosingReader(loop)
		if owner == nil {
			continue
		}
		name, named := readerName(owner)
		if !named || name == "" || !imported.Has(name) {
			continue
		}
		item := loopItem(loop)
		if item == nil || !enumeratesFolder(loop, fsBinding, directory) {
			continue
		}
		shadowedItem := false
		prefixes := []string{}
		maintanalysis.WalkNodes(loop.AsForInOrOfStatement().Statement, func(node *ast.Node) {
			if ast.IsIdentifier(node) && node.Text() == item.Text() && architecture.IntroducesBinding(node) {
				shadowedItem = true
			}
			if !ast.IsCallExpression(node) || !collectsAsText(node, fsBinding, item, directory) {
				return
			}
			prefix, applicable := applicablePrefix(node, loop, item, owner)
			if applicable && textResultUsed(source, node, loop) {
				prefixes = append(prefixes, prefix)
			}
		})
		if !shadowedItem {
			allPrefixes = append(allPrefixes, prefixes...)
		}
	}
	return allPrefixes
}

func textReaderPrefixes(
	fileSystem vfs.FS,
	root string,
	directory string,
	facts *jskit.Map[string, model.SourceFacts],
	usages []model.ModuleUsage,
) []string {
	prefixes := []string{}
	facts.Each(func(file string, sourceFacts model.SourceFacts) {
		known := false
		for _, folder := range sourceFacts.RuntimeFolders {
			if folder == directory {
				known = true
			}
		}
		if !known {
			return
		}
		imported := jskit.NewSet[string]()
		for _, usage := range usages {
			for _, moduleImport := range usage.Imports {
				if moduleImport.To == file && !moduleImport.Names.All {
					for _, name := range moduleImport.Names.Names {
						imported.Add(name)
					}
				}
			}
		}
		if imported.Len() == 0 {
			return
		}
		text, readable := readInside(fileSystem, root, platformJoin(root, file), "Exercise reader")
		if !readable || text == "" {
			return
		}
		prefixes = append(prefixes, readsDirectoryAsText(createSourceFile(file, text), directory, imported)...)
	})
	return prefixes
}

// manifestIds returns ok=false when the manifest does not parse (undefined in TypeScript); an empty set when it parses
// but lists nothing.
func manifestIds(text string) (map[int]bool, bool) {
	manifest, parsed := parseYamlDocument(text)
	if !parsed {
		// A parser error must never count as evidence that an ID is listed.
		return nil, false
	}
	if manifest.kind != yamlMapping {
		return map[int]bool{}, true
	}
	fixes := manifest.get("fixes")
	if fixes == nil || fixes.kind != yamlSequence {
		return map[int]bool{}, true
	}
	ids := map[int]bool{}
	for _, fix := range fixes.items {
		if fix.kind != yamlMapping {
			continue
		}
		identifier, explanation := fix.get("id"), fix.get("explanation")
		if identifier != nil && identifier.kind == yamlNumber && isSafeInteger(identifier.number) &&
			explanation != nil && explanation.kind == yamlString {
			ids[int(identifier.number)] = true
		}
	}
	return ids, true
}

func alignedExplanations(text string) string {
	// Some YAML readers accept a quoted explanation wrapped at column one. Limit compatibility
	// to prose inside an otherwise closed explanation and still require a complete YAML parse.
	return quotedExplanation.Replace(text, func(explanationMatch *jsre.Match) string {
		explanation := explanationMatch.Groups[0]
		indentation, _ := explanationMatch.Group(1)
		return plainContinuation.Replace(explanation, func(continuation *jsre.Match) string {
			newline, _ := continuation.Group(1)
			prose, _ := continuation.Group(2)
			if colonThenBlank.Test(prose) {
				return continuation.Groups[0]
			}
			return newline + indentation + "  " + prose
		})
	})
}

func consumedSources(evidence exerciseEvidence) map[string]bool {
	consumed := map[string]bool{}
	for _, command := range evidence.entryPoints.OperatorScripts.Commands.Values() {
		consumed[command] = true
	}
	fileSet := map[string]bool{}
	for _, file := range evidence.sourceFiles {
		fileSet[file] = true
	}
	workspace := rootunused.CreateWorkspaceResolver(fileSet, evidence.entryPoints.WorkspacePackages, evidence.entryPoints.WorkspaceEntries)
	directories := evidence.entryPoints.WorkspacePackages.Values()
	for _, moduleImport := range architecture.FileMatchImports(evidence.sourceFiles, evidence.usages, directories) {
		consumed[moduleImport.To] = true
	}
	for _, moduleImport := range evidence.entryPoints.SiblingUsages {
		consumed[moduleImport.To] = true
	}
	record := func(usage model.DeclarationUsage) {
		for _, moduleImport := range usage.Imports {
			consumed[moduleImport.To] = true
		}
		for _, reexport := range usage.Reexports {
			consumed[reexport.To] = true
		}
		for _, unresolved := range usage.Unresolved {
			if target, found := workspace.ResolveSpecifier(unresolved.Specifier); found && target != "" {
				consumed[target] = true
			}
		}
	}
	for _, usage := range evidence.usages {
		record(usage.DeclarationUsage)
	}
	for _, usage := range evidence.declarations {
		record(usage)
	}
	for index, usage := range evidence.usages {
		if usage.Executable || usage.ExportEquals {
			consumed[evidence.sourceFiles[index]] = true
		}
	}
	return consumed
}

func importedCall(call *ast.Node, binding *ast.Node) bool {
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	return ast.IsIdentifier(callee) && callee.Text() == binding.Text()
}

func normalNpmPackageLoad(call *ast.Node, createRequire *ast.Node, pathBinding *ast.Node, execSync *ast.Node) bool {
	arguments := tsx.Arguments(call)
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsIdentifier(callee) || len(arguments) != 1 {
		return false
	}
	if !importedCall(architecture.ResolvedPath(callee), createRequire) {
		return false
	}
	join := memberCall(arguments[0], pathBinding, "join")
	if join == nil || len(tsx.Arguments(join)) != 2 {
		return false
	}
	base, name := tsx.Arguments(join)[0], tsx.Arguments(join)[1]
	if !ast.IsStringLiteralLike(name) || !npmPackageName.Test(name.Text()) {
		return false
	}
	basename := posixBasename(name.Text())
	if variantPattern.Test(basename) || variantPattern.Test(basename+".js") {
		return false
	}
	resolved := architecture.ResolvedPath(base)
	if !ast.IsCallExpression(resolved) || len(tsx.Arguments(resolved)) > 0 {
		return false
	}
	command := memberCallReceiver(resolved, "trim")
	if command == nil || !importedCall(command, execSync) {
		return false
	}
	commandArguments := tsx.Arguments(command)
	return len(commandArguments) > 0 && ast.IsStringLiteralLike(commandArguments[0]) && commandArguments[0].Text() == "npm root -g"
}

// isGlobalPackageLoad: the package manager's global package directory and a fixed bare package name identify a package
// load, even when npm's configured prefix is relocated. Relative filenames remain unproven.
func isGlobalPackageLoad(fileSystem vfs.FS, root string, file string, site model.DynamicLoadSite) bool {
	if (site.Directory != nil && *site.Directory != "") || !scriptsFolder.Test(file) {
		return false
	}
	text, readable := readInside(fileSystem, root, platformJoin(root, file), "Package loader")
	if !readable || text == "" {
		return false
	}
	source := createSourceFile(file, text)
	createRequire := nodeImport(source, "node:module", "createRequire", false)
	pathBinding := nodeImport(source, "node:path", "", false)
	execSync := nodeImport(source, "node:child_process", "execSync", false)
	if createRequire == nil || pathBinding == nil || execSync == nil {
		return false
	}
	trusted := []*ast.Node{createRequire, pathBinding, execSync}
	names := map[string]bool{}
	for _, binding := range trusted {
		names[binding.Text()] = true
	}
	shadowed := false
	found := false
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if ast.IsIdentifier(node) && names[node.Text()] && node != createRequire && node != pathBinding && node != execSync &&
			architecture.IntroducesBinding(node) {
			shadowed = true
		}
		if !ast.IsCallExpression(node) {
			return
		}
		line, character := tsx.ECMALineAndCharacter(source, tsx.Start(source, node))
		if line+1 == site.Line && character+1 == site.Column {
			found = found || normalNpmPackageLoad(node, createRequire, pathBinding, execSync)
		}
	})
	return found && !shadowed
}

func projectDynamicLoads(fileSystem vfs.FS, evidence exerciseEvidence) []model.DynamicLoadSite {
	sites := []model.DynamicLoadSite{}
	for index, usage := range evidence.usages {
		for _, site := range usage.DynamicUnresolved {
			if site.FileMatch == nil && !isGlobalPackageLoad(fileSystem, evidence.root, evidence.sourceFiles[index], site) {
				sites = append(sites, site)
			}
		}
	}
	return sites
}

// duplicateSites is `[finding, ...related]` as the files of its sites; "" stands for a site without a file.
func duplicateSites(finding *rule.Finding) []string {
	sites := []string{finding.File()}
	related, _ := finding.Get("related")
	if entries, isArray := related.([]any); isArray {
		for _, entry := range entries {
			switch typed := entry.(type) {
			case *rule.Object:
				sites = append(sites, typed.String("file"))
			case *rule.Finding:
				sites = append(sites, typed.File())
			default:
				sites = append(sites, "")
			}
		}
	}
	return sites
}

// exerciseLesson is what the manifest lookup returns for a variant file.
type exerciseLesson struct {
	directory  string
	lessonSize int
}

// exerciseManifestLookup returns a function that gives the lesson of a variant file, or nil (undefined).
func exerciseManifestLookup(fileSystem vfs.FS, root string, inventory []string) func(file string, allowQuotedContinuation bool) *exerciseLesson {
	known := jskit.NewSet(inventory...)
	strict := map[string]map[int]bool{}
	compatible := map[string]map[int]bool{}
	return func(file string, allowQuotedContinuation bool) *exerciseLesson {
		variant, isVariant := manifestFor(file)
		if !isVariant || !known.Has(variant.manifest) {
			return nil
		}
		filename := platformJoin(root, variant.manifest)
		if _, cached := strict[filename]; !cached {
			text, readable := readInside(fileSystem, root, filename, "Exercise metadata")
			var ids map[int]bool
			if readable {
				ids, _ = manifestIds(text)
			}
			strict[filename] = ids
		}
		ids := strict[filename]
		if ids == nil && allowQuotedContinuation {
			if _, cached := compatible[filename]; !cached {
				var compatibleIds map[int]bool
				if text, readable := readInside(fileSystem, root, filename, "Exercise metadata"); readable {
					if aligned := alignedExplanations(text); aligned != text {
						compatibleIds, _ = manifestIds(aligned)
					}
				}
				compatible[filename] = compatibleIds
			}
			ids = compatible[filename]
		}
		if ids != nil && ids[variant.id] {
			return &exerciseLesson{directory: variant.directory, lessonSize: len(ids)}
		}
		return nil
	}
}

// manifestedExerciseSources maps each documented exercise file to its folder, in the order the files first appear.
func manifestedExerciseSources(
	groups []*rule.Finding,
	lookup func(file string, allowQuotedContinuation bool) *exerciseLesson,
	entryPoints model.EntryPoints,
) *jskit.Map[string, string] {
	manifested := jskit.NewMap[string, string]()
	files := jskit.NewSet[string]()
	for _, finding := range groups {
		for _, file := range duplicateSites(finding) {
			files.Add(file)
		}
	}
	for _, file := range files.Values() {
		if file == "" {
			continue
		}
		candidate := lookup(file, false)
		if candidate != nil && candidate.lessonSize >= 2 && entryPoints.IsPrivateApplication(file) {
			manifested.Set(file, candidate.directory)
		}
	}
	return manifested
}

func skippedOutsideExercises(
	skipped []model.SkippedFile,
	directory string,
	lookup func(file string, allowQuotedContinuation bool) *exerciseLesson,
) bool {
	for _, skippedFile := range skipped {
		if lesson := lookup(skippedFile.File, true); lesson == nil || lesson.directory != directory {
			return true
		}
	}
	return false
}

func contextualizeExerciseDuplicates(
	fileSystem vfs.FS,
	findings []*rule.Finding,
	evidence exerciseEvidence,
	snapshotIsCurrent func() bool,
) {
	groups := []*rule.Finding{}
	for _, finding := range findings {
		if finding.RuleID() == "duplicate-implementation" && finding.String("contextualReason") == "" {
			groups = append(groups, finding)
		}
	}
	if len(groups) == 0 {
		return
	}
	root := sharedcore.RealDirectory(fileSystem, evidence.root)
	lookup := exerciseManifestLookup(fileSystem, root, evidence.inventory)
	manifested := manifestedExerciseSources(groups, lookup, evidence.entryPoints)
	if manifested.Len() == 0 {
		return
	}
	readers := jskit.NewMap[string, []string]()
	directories := jskit.NewSet(manifested.Values()...)
	for _, directory := range directories.Values() {
		if skippedOutsideExercises(evidence.skipped, directory, lookup) {
			continue
		}
		prefixes := textReaderPrefixes(fileSystem, root, directory, evidence.facts, evidence.usages)
		if len(prefixes) > 0 {
			readers.Set(directory, prefixes)
		}
	}
	if readers.Len() == 0 {
		return
	}
	roots, hasRoots := compilerRoots(fileSystem, root, evidence.inventory)
	if !hasRoots {
		return
	}
	consumed := consumedSources(evidence)
	rootedEvidence := evidence
	rootedEvidence.root = root
	dynamics := projectDynamicLoads(fileSystem, rootedEvidence)
	isExercise := func(file string) bool {
		directory, documented := manifested.Get(file)
		if !documented {
			return false
		}
		prefixes, hasReader := readers.Get(directory)
		if !hasReader {
			return false
		}
		matchesPrefix := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(posixBasename(file), prefix) {
				matchesPrefix = true
				break
			}
		}
		if !matchesPrefix || roots.Has(system.FileKey(platformJoin(root, file))) || consumed[file] ||
			evidence.entryPoints.IsExecutableEntryPoint(file) {
			return false
		}
		for _, site := range dynamics {
			if site.Directory == nil || *site.Directory == "" || *site.Directory == "." || strings.HasPrefix(file, *site.Directory+"/") {
				return false
			}
		}
		return true
	}
	contextual := []*rule.Finding{}
	for _, finding := range groups {
		sites := duplicateSites(finding)
		exercises := jskit.NewSet[string]()
		exerciseCount := 0
		for _, file := range sites {
			if file != "" && isExercise(file) {
				exercises.Add(file)
				exerciseCount++
			}
		}
		if exercises.Len() >= 2 && len(sites)-exerciseCount <= 1 {
			contextual = append(contextual, finding)
		}
	}
	if len(contextual) == 0 || !snapshotIsCurrent() {
		return
	}
	for _, finding := range contextual {
		finding.Set("contextualReason", exerciseReason)
	}
}
