package maint

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	maintgraph "github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Identical private methods in classes of different files share one exported function.

const (
	maximumHelperSearchFiles = 400
	// A helper name another fix in this scan already creates gets a number, so both fixes apply in one run.
	maximumModuleNumber = 9
)

// methodShape is the method from its parameters to its closing brace, without the class indentation; false when that
// would change a literal or the lines are not indented under the method.
func methodShape(site *duplicateSite) (string, bool) {
	fn, source := site.fn, site.source
	if hasMultilineLiteral(fn) || lineContinuation.Test(text(fn)) {
		return "", false
	}
	content := strings.ReplaceAll(source.Text()[fn.Name().End():fn.End()], "\r\n", "\n")
	head, rest, _ := strings.Cut(content, "\n")
	body, ok := dedentLines(rest, indentationAt(source.Text(), start(fn)))
	if !ok {
		return "", false
	}
	return head + "\n" + body, true
}

func isAsync(fn *ast.Node) bool {
	for _, modifier := range modifierNodes(fn) {
		if modifier.Kind == ast.KindAsyncKeyword {
			return true
		}
	}
	return false
}

func importDeclarationOf(declaration *ast.Node) *ast.Node {
	var owner *ast.Node
	switch {
	case ast.IsImportSpecifier(declaration):
		owner = ancestor(declaration, 3)
	case ast.IsImportClause(declaration):
		owner = parent(declaration)
	case ast.IsNamespaceImport(declaration):
		owner = ancestor(declaration, 2)
	}
	if owner != nil && ast.IsImportDeclaration(owner) {
		return owner
	}
	return nil
}

// methodReference is a name a method reads: one of its own declarations, a global, or an import.
type methodReference struct {
	key      string
	name     string
	hasName  bool
	imported *ast.Node
	binding  *ast.Node
}

// methodReferences is each name the method refers to; false when it reads a class or module-private name, which a
// function in another module could not see.
func (r *run) methodReferences(site *duplicateSite, typeChecker *checker.Checker) ([]methodReference, bool) {
	fn := site.fn
	var references []methodReference
	movable := true
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if !movable {
			return
		}
		owner := parent(node)
		skipped := node == fn.Name() ||
			(owner != nil && ast.IsPropertyAccessExpression(owner) && owner.Name() == node) ||
			(owner != nil && ast.IsQualifiedName(owner) && owner.AsQualifiedName().Right == node)
		if ast.IsIdentifier(node) && !skipped {
			declaration := symbolDeclaration(typeChecker, node)
			var imported *ast.Node
			if declaration != nil {
				imported = importDeclarationOf(declaration)
			}
			switch {
			case declaration == nil:
				references = append(references, methodReference{key: "global:" + node.Text(), name: node.Text(), hasName: true})
			case contains(fn, declaration):
				references = append(references, methodReference{key: "local"})
			case imported != nil:
				if specifier, ok := moduleSpecifierText(imported); ok {
					source := r.moduleKey(site.fileName(), specifier)
					references = append(references, methodReference{
						key: "import:" + source + "#" + node.Text(), name: node.Text(), hasName: true, imported: imported, binding: declaration,
					})
				} else {
					movable = false
				}
			default:
				movable = false
			}
		}
		forEachChild(node, visit)
	}
	visit(fn)
	return references, movable
}

// elementTexts is the text of each element whose presence in bindings equals bound.
func elementTexts(elements, bindings []*ast.Node, bound bool) []string {
	var texts []string
	for _, element := range elements {
		if slices.Contains(bindings, element) == bound {
			texts = append(texts, text(element))
		}
	}
	return texts
}

// helperImports is the helper module's copy of each import the method uses, written relative to the new module's
// folder.
func (r *run) helperImports(site *duplicateSite, references []methodReference, folder string) []string {
	var declarations []*ast.Node
	used := map[*ast.Node][]*ast.Node{}
	for _, reference := range references {
		if reference.imported == nil || reference.binding == nil {
			continue
		}
		if _, seen := used[reference.imported]; !seen {
			declarations = append(declarations, reference.imported)
		}
		if !slices.Contains(used[reference.imported], reference.binding) {
			used[reference.imported] = append(used[reference.imported], reference.binding)
		}
	}
	quote := quoteOf(site.source)
	var lines []string
	for _, declaration := range declarations {
		bindings := used[declaration]
		specifier, _ := moduleSpecifierText(declaration)
		if strings.HasPrefix(specifier, ".") {
			target := nodepath.Posix.Join(nodepath.Posix.Dirname(site.file), specifier)
			specifier = nodepath.Posix.Relative(posixCwd, folder, target)
			if !strings.HasPrefix(specifier, ".") {
				specifier = "./" + specifier
			}
		}
		clause := declaration.AsImportDeclaration().ImportClause
		if clause == nil {
			continue
		}
		var parts []string
		if slices.Contains(bindings, clause) && clause.Name() != nil {
			parts = append(parts, clause.Name().Text())
		}
		named := clause.AsImportClause().NamedBindings
		if named != nil && slices.Contains(bindings, named) && ast.IsNamespaceImport(named) {
			parts = append(parts, "* as "+named.Name().Text())
		}
		if named != nil && ast.IsNamedImports(named) {
			elements := elementTexts(named.AsNamedImports().Elements.Nodes, bindings, true)
			if len(elements) > 0 {
				parts = append(parts, "{ "+strings.Join(elements, ", ")+" }")
			}
		}
		typeOnly := ""
		if clause.IsTypeOnly() {
			typeOnly = "type "
		}
		lines = append(lines, "import "+typeOnly+strings.Join(parts, ", ")+" from "+quote+specifier+quote+";")
	}
	return lines
}

func commonFolder(files []string) string {
	split := make([][]string, len(files))
	for index, file := range files {
		split[index] = strings.Split(nodepath.Posix.Dirname(file), "/")
	}
	length := len(split[0])
	for _, segments := range split[1:] {
		shared := 0
		for shared < min(length, len(segments)) && segments[shared] == split[0][shared] {
			shared++
		}
		length = shared
	}
	return strings.Join(split[0][:length], "/")
}

type methodCandidate struct {
	site          *duplicateSite
	shape         string
	references    []methodReference
	referenceKeys string
}

// sharedMethodCandidate is the method as a candidate to share; false when a function in another module could not
// stand in for it.
func (r *run) sharedMethodCandidate(site *duplicateSite, helper string, typeChecker *checker.Checker) (methodCandidate, bool) {
	fn := site.fn
	method := fn.AsMethodDeclaration()
	if !ast.IsClassLike(parent(fn)) || !strings.HasSuffix(site.file, ".ts") || r.testPath(site.fileName(), site.file) ||
		!ast.IsExternalModule(site.source) || method.PostfixToken != nil || method.AsteriskToken != nil ||
		len(tsx.Statements(fn.Body())) == 0 || !simpleParameters(fn) || callSensitive(fn) || hasParameterNamed(fn, helper) {
		return methodCandidate{}, false
	}
	shape, shapeOK := methodShape(site)
	references, referencesOK := r.methodReferences(site, typeChecker)
	if !shapeOK || !referencesOK {
		return methodCandidate{}, false
	}
	keys := make([]string, len(references))
	for index, reference := range references {
		keys[index] = strconv.Quote(reference.key)
	}
	return methodCandidate{site: site, shape: shape, references: references, referenceKeys: strings.Join(keys, ",")}, true
}

// largestSharedMethodGroup is the largest set of candidates that agree on text and on what every name refers to; the
// first set on a tie.
func (r *run) largestSharedMethodGroup(sites []*duplicateSite, helper string, typeChecker *checker.Checker) []methodCandidate {
	var order []string
	groups := map[string][]methodCandidate{}
	for _, site := range sites {
		candidate, ok := r.sharedMethodCandidate(site, helper, typeChecker)
		if !ok {
			continue
		}
		key := candidate.shape + "\x00" + candidate.referenceKeys
		if isAsync(site.fn) {
			key = "async\x00" + key
		}
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], candidate)
	}
	var largest []methodCandidate
	for _, key := range order {
		if len(groups[key]) > len(largest) {
			largest = groups[key]
		}
	}
	if len(largest) > 1 {
		return largest
	}
	return nil
}

// folderFiles is the names of the folder's regular files; none when it cannot be read. Links are left out, as
// Dirent.isFile() is false for them: one could lead outside the project.
func (r *run) folderFiles(folder string) []string {
	entries := r.options.FS.GetAccessibleEntries(tspath.NormalizePath(folder))
	return slices.DeleteFunc(slices.Clone(entries.Files), func(name string) bool {
		_, linked := entries.Symlinks[name]
		return linked
	})
}

// exportedFunctionsIn is the exported top-level functions of a file, parsed from disk.
func (r *run) exportedFunctionsIn(file string) []*functionInFile {
	content, ok := r.options.FS.ReadFile(tspath.NormalizePath(file))
	if !ok {
		return nil
	}
	content = strings.TrimPrefix(content, "\uFEFF")
	if !strings.Contains(content, "export") || !strings.Contains(content, "function") {
		return nil
	}
	source := sitefix.Parse(file, content, core.GetScriptKindFromFileName(file))
	var functions []*functionInFile
	for _, statement := range tsx.Statements(source.AsNode()) {
		// Reuse inserts a named import, which cannot reference a default-only export.
		if isNamedFunctionDeclaration(statement) && exported(statement) && !tsx.HasModifier(statement, ast.KindDefaultKeyword) {
			functions = append(functions, &functionInFile{fn: statement, source: source, fileName: file})
		}
	}
	return functions
}

func (r *run) pathInsideOrEqual(parentPath string, child string) bool {
	paths := r.paths()
	relative := paths.Relative(r.cwd(), parentPath, child)
	return !(relative == ".." || strings.HasPrefix(relative, ".."+paths.Sep()) || paths.IsAbsolute(relative))
}

// exportMatch is what an exported function must match to replace a method.
type exportMatch struct {
	site       *duplicateSite
	references []methodReference
	key        string
	typeText   string
	typed      bool
}

// matchingExport is the first exported function of the file with the method's implementation, or nil.
func (r *run) matchingExport(file string, method exportMatch) *functionInFile {
	for _, existing := range r.exportedFunctionsIn(file) {
		existingType := existing.fn.Type()
		if (existingType != nil) != method.typed || (method.typed && text(existingType) != method.typeText) ||
			isGenerator(existing.fn) || callSensitive(existing.fn) {
			continue
		}
		key, keyOK := maintgraph.CanonicalKey(existing.source, existing.fn, true)
		if keyOK && key == method.key && r.sameReferences(method.site, method.references, existing) {
			return existing
		}
	}
	return nil
}

// findExistingHelper is a function the project already exports with the method's implementation, such as one an
// earlier fix created: the first of the exported top-level functions in the folders from the method's up to the
// project root.
func (r *run) findExistingHelper(group []methodCandidate, projectRoot string) *functionInFile {
	site, references := group[0].site, group[0].references
	fn := site.fn
	methodKey, methodKeyOK := maintgraph.CanonicalKey(site.source, fn, true)
	if !methodKeyOK {
		return nil
	}
	methodType, methodTyped := "", fn.Type() != nil
	if methodTyped {
		methodType = text(fn.Type())
	}
	method := exportMatch{site, references, methodKey, methodType, methodTyped}
	paths := r.paths()
	groupFiles := map[string]bool{}
	for _, member := range group {
		groupFiles[r.resolve(member.site.fileName())] = true
	}
	scanned := 0
	for current := paths.Dirname(r.resolve(site.fileName())); r.pathInsideOrEqual(projectRoot, current); current = paths.Dirname(current) {
		names := r.folderFiles(current)
		for _, name := range names {
			file := paths.Join(current, name)
			if !strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".d.ts") || r.testPath(file, "") || groupFiles[file] {
				continue
			}
			scanned++
			if scanned > maximumHelperSearchFiles {
				return nil
			}
			if existing := r.matchingExport(file, method); existing != nil {
				return existing
			}
		}
		if paths.Relative(r.cwd(), projectRoot, current) == "" || slices.Contains(names, "package.json") ||
			slices.Contains(names, "tsconfig.json") {
			return nil
		}
	}
	return nil
}

// importedNamesOf is the import bindings of a module by local name, each as the module and exported name it stands
// for.
func (r *run) importedNamesOf(existing *functionInFile) map[string]string {
	names := map[string]string{}
	for _, declaration := range moduleImports(existing.source) {
		for _, binding := range importBindings(declaration) {
			names[binding.name] = r.importedBinding(binding.binding, existing.fileName)
		}
	}
	return names
}

// sameReferences: every name the method reads means the same thing inside the existing function's module.
func (r *run) sameReferences(site *duplicateSite, references []methodReference, existing *functionInFile) bool {
	importedNames := r.importedNamesOf(existing)
	for _, reference := range references {
		if reference.key == "local" || !reference.hasName {
			continue
		}
		if reference.imported != nil && reference.binding != nil {
			if importedNames[reference.name] != r.importedBinding(reference.binding, site.fileName()) {
				return false
			}
			continue
		}
		if r.bindingDeclared(existing.source, reference.name, existing.fn) {
			return false
		}
	}
	return true
}

// boundToClass: a call belongs to the class that declares the method only when no function between them rebinds
// `this`.
func boundToClass(node *ast.Node, classNode *ast.Node) bool {
	for current := parent(node); current != nil; current = parent(current) {
		if current == classNode {
			return true
		}
		if ast.IsFunctionDeclaration(current) || ast.IsFunctionExpression(current) || ast.IsClassLike(current) ||
			ast.IsObjectLiteralExpression(current) {
			return false
		}
		if isStaticMember(current) {
			return false
		}
	}
	return false
}

func isStaticMember(node *ast.Node) bool {
	if !ast.IsClassElement(node) || !ast.CanHaveModifiers(node) {
		return false
	}
	for _, modifier := range modifierNodes(node) {
		if modifier.Kind == ast.KindStaticKeyword {
			return true
		}
	}
	return false
}

// inlineCallEdits points every `this.<name>(args)` call at local, for a private method that only forwards its
// parameters and that nothing else can reach; false when any use needs the method to stay.
func inlineCallEdits(site *duplicateSite, local string) ([]sitefix.Edit, bool) {
	fn, source := site.fn, site.source
	modifiers := modifierNodes(fn)
	if len(modifiers) != 1 || modifiers[0].Kind != ast.KindPrivateKeyword {
		return nil, false
	}
	if _, ok := firstLeadingComment(source.Text(), fn.Pos()); ok {
		return nil, false
	}
	name, named := propertyNameText(fn.Name())
	parameterCount := len(functionParameters(fn))
	classNode := parent(fn)
	var edits []sitefix.Edit
	inlinable := true
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if !inlinable || node == fn {
			return
		}
		if ast.IsElementAccessExpression(node) {
			if argument := node.AsElementAccessExpression().ArgumentExpression; ast.IsStringLiteralLike(argument) {
				inlinable = !named || argument.Text() != name
			}
		}
		if ast.IsPropertyAccessExpression(node) && named && node.Name().Text() == name {
			call := parent(node)
			inlinable = node.Expression().Kind == ast.KindThisKeyword && call != nil && ast.IsCallExpression(call) &&
				call.Expression() == node && call.AsCallExpression().QuestionDotToken == nil &&
				call.AsCallExpression().TypeArguments == nil && len(call.Arguments()) == parameterCount &&
				!slices.ContainsFunc(call.Arguments(), ast.IsSpreadElement) && boundToClass(call, classNode)
			if inlinable {
				edits = append(edits, sitefix.Edit{Start: start(node), End: node.End(), NewText: local})
			}
		}
		forEachChild(node, visit)
	}
	visit(source.AsNode())
	return edits, inlinable
}

// siteEdits is everything one file needs once its method is shared: calls go to local directly when possible, and
// the method otherwise stays as a delegating wrapper.
func siteEdits(site *duplicateSite, local string) ([]sitefix.Edit, bool) {
	fn, source := site.fn, site.source
	calls, inlined := inlineCallEdits(site, local)
	var methodEdits []sitefix.Edit
	removed := fn.Body()
	if inlined {
		methodEdits = append([]sitefix.Edit{removal(fn, source)}, calls...)
		removed = fn
	} else {
		var ok bool
		if methodEdits, ok = delegation(site, local); !ok {
			return nil, false
		}
	}
	imports, ok := strandedImportRemovals(source, removed)
	if !ok {
		return nil, false
	}
	return append(methodEdits, imports...), true
}

// localNameFor is the name the file uses for the shared function; a prefixed one when the file already declares the
// plain name.
func (r *run) localNameFor(source *ast.SourceFile, helper string, fn *ast.Node) (string, bool) {
	if !r.bindingDeclared(source, helper, fn) {
		return helper, true
	}
	local := "shared" + capitalized(helper)
	if nameUsed(source.AsNode(), local) {
		return "", false
	}
	return local, true
}

var typeScriptSpecifier = jsre.MustCompile(`\.[cm]?tsx?$`, "")

func (r *run) addNewModuleImport(site *duplicateSite, file string, helper string, local string, edits []sitefix.Edit) ([]sitefix.Edit, bool) {
	source := site.source
	content := source.Text()
	imports := moduleImports(source)
	var relativeImports []*ast.Node
	for _, statement := range imports {
		specifier, _ := moduleSpecifierText(statement)
		if strings.HasPrefix(specifier, ".") {
			if typeScriptSpecifier.Test(specifier) {
				return nil, false
			}
			relativeImports = append(relativeImports, statement)
		}
	}
	var anchor *ast.Node
	if len(relativeImports) > 0 {
		anchor = relativeImports[len(relativeImports)-1]
	} else if len(imports) > 0 {
		anchor = imports[len(imports)-1]
	} else {
		return nil, false
	}
	quote := quoteOf(source)
	specifier := r.relativeSpecifier(site.file, file, source)
	named := helper
	if local != helper {
		named = helper + " as " + local
	}
	at := lineEnd(content, anchor.End())
	return withInsertion(edits, sitefix.Edit{Start: at, End: at, NewText: newlineOf(content) + "import { " + named + " } from " + quote + specifier + quote + ";"})
}

type newHelperModule struct {
	file, text     string
	sharesNameWith string
}

var upperCaseLetter = jsre.MustCompile(`[A-Z]`, "")

// newHelperModule is the module that would hold the shared function, in the nearest folder the files have in common.
func (r *run) newHelperModule(group []methodCandidate, helper string) (newHelperModule, bool) {
	references, shape := group[0].references, group[0].shape
	sites := make([]*duplicateSite, len(group))
	files := make([]string, len(group))
	sources := make([]*ast.SourceFile, len(group))
	for index, member := range group {
		sites[index], files[index], sources[index] = member.site, member.site.file, member.site.source
	}
	first := sites[0]
	folder := commonFolder(files)
	if folder == "" || folder == "." {
		return newHelperModule{}, false
	}
	neighbors := r.readDir(folder)
	plainStem := moduleStem(helper, neighbors)
	numberedSeparator := "-"
	if plainStem == helper && upperCaseLetter.Test(helper) {
		numberedSeparator = ""
	}
	header, ok := sharedLicense(sources)
	if !ok {
		return newHelperModule{}, false
	}
	// A numbered name never shadows the project's own module of the plain name, or a file another fix creates.
	occupiedNames := append(append([]string(nil), neighbors...), claimedModuleNames(folder, r.claimedModules())...)
	plainCollision := occupiedModuleName(plainStem, occupiedNames)
	stem := plainStem
	for number := 2; occupiedModuleName(stem, occupiedNames) != ""; number++ {
		if number > maximumModuleNumber {
			return newHelperModule{}, false
		}
		stem = plainStem + numberedSeparator + strconv.Itoa(number)
	}
	file := folder + "/" + stem + ".ts"
	for _, reference := range references {
		if reference.imported == nil {
			continue
		}
		specifier, _ := moduleSpecifierText(reference.imported)
		if !strings.HasPrefix(specifier, ".") {
			continue
		}
		target := nodepath.Posix.Join(nodepath.Posix.Dirname(first.file), specifier)
		if maintgraph.CrossesBoundary(r.options.Boundaries, file, target) {
			return newHelperModule{}, false
		}
	}
	imports := r.helperImports(first, references, folder)
	keyword := "export function " + helper
	if isAsync(first.fn) {
		keyword = "export async function " + helper
	}
	moduleText := keyword + shape + "\n"
	if len(imports) > 0 {
		moduleText = strings.Join(imports, "\n") + "\n\n" + moduleText
	}
	created := newHelperModule{file: file, text: header + strings.ReplaceAll(moduleText, "\n", newlineOf(first.source.Text()))}
	if plainCollision != "" {
		created.sharesNameWith = folder + "/" + plainCollision
	}
	return created, true
}

func (r *run) sharedMethodTargets(group []methodCandidate, sharedName string, existing *functionInFile, created *newHelperModule) ([]sitefix.Target, bool) {
	var targets []sitefix.Target
	for _, member := range group {
		site := member.site
		var imported importEditResult
		var local string
		var ok bool
		if existing != nil {
			if imported, ok = r.importEdit(site, existing, site.fn); ok {
				local = imported.local
			}
		} else {
			local, ok = r.localNameFor(site.source, sharedName, site.fn)
		}
		if !ok || local == "" || hasParameterNamed(site.fn, local) {
			return nil, false
		}
		edits, ok := siteEdits(site, local)
		if !ok {
			return nil, false
		}
		withImport := edits
		switch {
		case existing != nil:
			if imported.edit != nil {
				if withImport, ok = withInsertion(edits, *imported.edit); !ok {
					return nil, false
				}
			}
		case created != nil:
			if withImport, ok = r.addNewModuleImport(site, created.file, sharedName, local, edits); !ok {
				return nil, false
			}
		default:
			return nil, false
		}
		targets = append(targets, sitefix.Target{File: site.file, Edits: withImport})
	}
	return targets, true
}

var lowerCamelName = jsre.MustCompile(`^[a-z][A-Za-z0-9]*$`, "")

// shareClassMethods: identical private methods in classes of different files call one exported function, found in
// the project when it already has one with this implementation and otherwise created in a new module. A method that
// cannot be removed stays and delegates to it. Methods that differ from the largest identical set are left alone.
func (r *run) shareClassMethods(sites []*duplicateSite, typeChecker *checker.Checker) *sitefix.Result {
	files := map[string]bool{}
	for _, site := range sites {
		files[site.file] = true
	}
	if len(files) != len(sites) {
		return nil
	}
	helper := ""
	if name := sites[0].fn.Name(); ast.IsIdentifier(name) {
		helper = name.Text()
	}
	if !lowerCamelName.Test(helper) {
		return nil
	}
	group := r.largestSharedMethodGroup(sites, helper, typeChecker)
	if group == nil {
		return nil
	}
	// The exported function's own name would shadow an outer name the body reads.
	for _, reference := range group[0].references {
		if reference.hasName && reference.name == helper {
			return nil
		}
	}
	first := group[0].site
	projectRoot := r.projectRoot(first)
	existing := r.findExistingHelper(group, projectRoot)
	var created *newHelperModule
	targetFile := ""
	if existing != nil {
		targetFile = normalizeSlashes(r.paths().Relative(r.cwd(), projectRoot, existing.fileName))
	} else if module, ok := r.newHelperModule(group, helper); ok {
		created = &module
		targetFile = module.file
	}
	if targetFile == "" {
		return nil
	}
	for _, member := range group {
		if maintgraph.CrossesBoundary(r.options.Boundaries, member.site.file, targetFile) {
			return nil
		}
	}
	sharedName := helper
	if existing != nil {
		sharedName = existing.fn.Name().Text()
	}
	targets, ok := r.sharedMethodTargets(group, sharedName, existing, created)
	if !ok {
		return nil
	}
	result := &sitefix.Result{Targets: targets, RequiresReview: true}
	if existing != nil {
		result.Note = "Calls the exported function the project already has with this implementation, so no new module is created. Verify that these methods should evolve with it and that removed imports had no needed side effects."
		return result
	}
	result.CreatedModule = &sitefix.CreatedModule{File: created.file, Text: created.text}
	result.RequiresExplicitSelection = true
	result.Note = "Moves identical private methods into a new shared module, and calls go to it. Verify that these methods should evolve together, that removed imports had no needed side effects and that your build includes the new module."
	if created.sharesNameWith != "" {
		result.Note += " " + created.sharesNameWith + " already occupies the unnumbered module name; check whether the helper can be shared."
	}
	return result
}
