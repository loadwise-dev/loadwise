package maint

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// duplicate-edits.ts: the edits that make a copy call the kept implementation.

// duplicateSite is one function a duplicate-implementation finding points at, with the file it was parsed from.
type duplicateSite struct {
	file   string
	entry  *sitefix.File
	source *ast.SourceFile
	fn     *ast.Node
}

// fileName is sourceFile.fileName of the JavaScript loader: the resolved path.
func (site *duplicateSite) fileName() string { return site.entry.Absolute }

func (r *run) siteAt(location *jsv.Object) *duplicateSite {
	name, ok := location.Get("file").(string)
	if !ok {
		return nil
	}
	line, lineOK := location.Number("line")
	column, columnOK := location.Number("column")
	if !lineOK || !columnOK {
		return nil
	}
	entry := r.load.Load(name)
	if entry == nil || entry.Source == nil || !(line >= 1 && int(line) <= len(entry.LineStarts)) ||
		line != float64(int(line)) || column != float64(int(column)) {
		return nil
	}
	node := innermostNodeAt(entry.Source, sitefix.OffsetAt(entry, int(line), int(column)))
	if node == nil {
		return nil
	}
	fn := flaggedFunction(node)
	if fn == nil || !hasBlockBody(fn) {
		return nil
	}
	return &duplicateSite{file: name, entry: entry, source: entry.Source, fn: fn}
}

func isGenerator(fn *ast.Node) bool {
	switch fn.Kind {
	case ast.KindFunctionDeclaration:
		return fn.AsFunctionDeclaration().AsteriskToken != nil
	case ast.KindFunctionExpression:
		return fn.AsFunctionExpression().AsteriskToken != nil
	case ast.KindMethodDeclaration:
		return fn.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

func isArrowSite(site *duplicateSite) bool  { return ast.IsArrowFunction(site.fn) }
func isMethodSite(site *duplicateSite) bool { return ast.IsMethodDeclaration(site.fn) }

func isNamedFunctionDeclaration(node *ast.Node) bool {
	return ast.IsFunctionDeclaration(node) && node.Name() != nil && node.Body() != nil
}

// moduleSpecifierText is declaration.moduleSpecifier.text of a string-literal import; false for any other.
func moduleSpecifierText(declaration *ast.Node) (string, bool) {
	specifier := declaration.AsImportDeclaration().ModuleSpecifier
	if !ast.IsStringLiteral(specifier) {
		return "", false
	}
	return specifier.Text(), true
}

// parameterName is the text of a parameter's name; false for a destructuring pattern.
func parameterName(parameter *ast.Node) (string, bool) {
	if name := parameter.Name(); ast.IsIdentifier(name) {
		return name.Text(), true
	}
	return "", false
}

// propertyNameText is the text of a method's name; false for a computed one.
func propertyNameText(name *ast.Node) (string, bool) {
	switch name.Kind {
	case ast.KindIdentifier, ast.KindPrivateIdentifier, ast.KindStringLiteral, ast.KindNumericLiteral,
		ast.KindNoSubstitutionTemplateLiteral, ast.KindBigIntLiteral:
		return name.Text(), true
	}
	return "", false
}

func hasParameterNamed(fn *ast.Node, name string) bool {
	for _, parameter := range functionParameters(fn) {
		if text, ok := parameterName(parameter); ok && text == name {
			return true
		}
	}
	return false
}

// callSensitive: code that depends on how the function is called, so a plain call from elsewhere would behave
// differently.
func callSensitive(fn *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		switch node.Kind {
		case ast.KindThisKeyword, ast.KindSuperKeyword, ast.KindYieldExpression, ast.KindMetaProperty:
			return true
		}
		if ast.IsIdentifier(node) && node.Text() == "arguments" {
			return true
		}
		return someChild(node, visit)
	}
	return visit(fn.Body()) || isGenerator(fn)
}

func exported(node *ast.Node) bool {
	if !ast.CanHaveModifiers(node) {
		return false
	}
	for _, modifier := range modifierNodes(node) {
		if modifier.Kind == ast.KindExportKeyword {
			return true
		}
	}
	return false
}

// canonicalCandidate: a top-level function in a module that is not a test, so importing it runs no test registration.
func (r *run) canonicalCandidate(site *duplicateSite) bool {
	fn := site.fn
	return isNamedFunctionDeclaration(fn) && ast.IsSourceFile(parent(fn)) && !r.testPath(site.fileName(), site.file) &&
		ast.IsExternalModule(site.source) && !callSensitive(fn)
}

// testPath is testPathKindInProject(file, () => relative) !== ” (relative "" for none); without a file system the
// fix is left to the JavaScript.
func (r *run) testPath(file string, relative string) bool {
	if r.options.FS == nil {
		panic(undecidedTypeOrder{})
	}
	var relativeToScan func(string) string
	if relative != "" {
		relativeToScan = func(string) string { return relative }
	}
	return sharedmisc.TestPathKindInProject(r.options.FS, file, relativeToScan) != sharedmisc.TestPathNone
}

func simpleParameters(fn *ast.Node) bool {
	for _, parameter := range functionParameters(fn) {
		name := parameter.Name()
		if !ast.IsIdentifier(name) || parameter.Initializer() != nil || name.Text() == "this" {
			return false
		}
	}
	return true
}

// bindingDeclared: a local name that an import or a top-level declaration would clash with.
func bindingDeclared(source *ast.SourceFile, name string, except *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node == except {
			return false
		}
		switch node.Kind {
		case ast.KindVariableDeclaration, ast.KindFunctionDeclaration, ast.KindClassDeclaration, ast.KindParameter,
			ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport, ast.KindEnumDeclaration,
			ast.KindBindingElement, ast.KindFunctionExpression, ast.KindClassExpression:
			if declared := node.Name(); declared != nil && ast.IsIdentifier(declared) && declared.Text() == name {
				return true
			}
		}
		return someChild(node, visit)
	}
	return visit(source.AsNode())
}

// moduleImports are the file's imports whose module specifier is a string literal.
func moduleImports(source *ast.SourceFile) []*ast.Node {
	var imports []*ast.Node
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsImportDeclaration(statement) {
			if _, ok := moduleSpecifierText(statement); ok {
				imports = append(imports, statement)
			}
		}
	}
	return imports
}

// strandedImport is an import binding (default clause, namespace or named element) used only inside a removed node.
type strandedImport struct {
	declaration *ast.Node
	binding     *ast.Node
	name        string
}

func importBindings(declaration *ast.Node) []strandedImport {
	var bound []strandedImport
	clause := declaration.AsImportDeclaration().ImportClause
	if clause == nil {
		return nil
	}
	if name := clause.Name(); name != nil {
		bound = append(bound, strandedImport{declaration, clause, name.Text()})
	}
	named := clause.AsImportClause().NamedBindings
	if named != nil && ast.IsNamespaceImport(named) {
		bound = append(bound, strandedImport{declaration, named, named.Name().Text()})
	}
	if named != nil && ast.IsNamedImports(named) {
		for _, element := range named.AsNamedImports().Elements.Nodes {
			bound = append(bound, strandedImport{declaration, element, element.Name().Text()})
		}
	}
	return bound
}

func strandedImports(source *ast.SourceFile, removed *ast.Node) []strandedImport {
	imports := moduleImports(source)
	var bound []strandedImport
	for _, declaration := range imports {
		bound = append(bound, importBindings(declaration)...)
	}
	var stranded []strandedImport
	for _, binding := range bound {
		if !nameUsed(removed, binding.name) {
			continue
		}
		var usedElsewhere func(node *ast.Node) bool
		usedElsewhere = func(node *ast.Node) bool {
			if node == removed || slices.Contains(imports, node) {
				return false
			}
			if ast.IsIdentifier(node) && node.Text() == binding.name {
				return true
			}
			return someChild(node, usedElsewhere)
		}
		if !usedElsewhere(source.AsNode()) {
			stranded = append(stranded, binding)
		}
	}
	return stranded
}

// inertVariable: loading the declaration's value runs no code.
func inertVariable(declaration *ast.Node) bool {
	if !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	initializer := declaration.Initializer()
	if initializer == nil {
		return true
	}
	value := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	return ast.IsLiteralExpression(value) || ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) ||
		value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindNullKeyword
}

// inertModule: importing the module runs no code beyond the modules the caller already loads.
func (r *run) inertModule(source *ast.SourceFile, fileName string, loadedModules map[string]bool) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		switch {
		case ast.IsImportDeclaration(statement):
			clause := statement.AsImportDeclaration().ImportClause
			if clause != nil && clause.IsTypeOnly() {
				continue
			}
			specifier, ok := moduleSpecifierText(statement)
			if !ok || !loadedModules[r.moduleKey(fileName, specifier)] {
				return false
			}
		case ast.IsFunctionDeclaration(statement), ast.IsInterfaceDeclaration(statement), ast.IsTypeAliasDeclaration(statement):
		case ast.IsExportDeclaration(statement):
			export := statement.AsExportDeclaration()
			if export.ModuleSpecifier != nil && !export.IsTypeOnly {
				return false
			}
		case ast.IsVariableStatement(statement):
			for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				if !inertVariable(declaration) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

var (
	explicitJSExtension = jsre.MustCompile(`^\.{1,2}\/.*\.[cm]?js$`, "")
	typeScriptExtension = jsre.MustCompile(`\.([cm]?)tsx?$`, "")
)

// relativeSpecifier is the import specifier from one file to another, in the importing file's style.
func (r *run) relativeSpecifier(fromFile string, toFile string, source *ast.SourceFile) string {
	paths := r.paths()
	specifier := normalizeSlashes(paths.Relative(r.cwd(), paths.Dirname(fromFile), toFile))
	explicitExtensions := false
	for _, declaration := range moduleImports(source) {
		text, _ := moduleSpecifierText(declaration)
		if explicitJSExtension.Test(text) {
			explicitExtensions = true
			break
		}
	}
	if explicitExtensions {
		specifier = typeScriptExtension.Replace(specifier, func(match *jsre.Match) string { return "." + match.Groups[1] + "js" })
	} else {
		specifier = stripExtension(specifier)
	}
	if strings.HasPrefix(specifier, ".") {
		return specifier
	}
	return "./" + specifier
}

// normalizeSlashes is shared/system/posix-path normalizeSlashes.
func normalizeSlashes(path string) string { return strings.ReplaceAll(path, "\\", "/") }

func quoteOf(source *ast.SourceFile) string {
	if imports := moduleImports(source); len(imports) > 0 &&
		strings.HasPrefix(text(imports[0].AsImportDeclaration().ModuleSpecifier), `"`) {
		return `"`
	}
	return "'"
}

func runtimeImport(declaration *ast.Node) bool {
	clause := declaration.AsImportDeclaration().ImportClause
	if clause == nil {
		return true
	}
	if clause.IsTypeOnly() {
		return false
	}
	if clause.Name() != nil {
		return true
	}
	named := clause.AsImportClause().NamedBindings
	if named == nil {
		return false
	}
	if ast.IsNamespaceImport(named) {
		return true
	}
	for _, item := range named.AsNamedImports().Elements.Nodes {
		if !item.IsTypeOnly() {
			return true
		}
	}
	return false
}

// importEdit is what makes `local` refer to the canonical function in the copy's file: the edit is nil when the name
// is already imported. ok is false when the import cannot be added without changing load order.
type importEditResult struct {
	local string
	edit  *sitefix.Edit
}

func (r *run) importEdit(copy *duplicateSite, canonical *functionInFile, removedDeclaration *ast.Node) (importEditResult, bool) {
	source := copy.source
	content := source.Text()
	targetKey := stripExtension(r.resolve(canonical.fileName))
	name := canonical.fn.Name().Text()
	imports := moduleImports(source)
	var runtimeImports []*ast.Node
	for _, declaration := range imports {
		if runtimeImport(declaration) {
			runtimeImports = append(runtimeImports, declaration)
		}
	}
	var existing *ast.Node
	for _, declaration := range runtimeImports {
		specifier, _ := moduleSpecifierText(declaration)
		if r.moduleKey(copy.fileName(), specifier) == targetKey {
			existing = declaration
			break
		}
	}
	var namedImports *ast.Node
	if existing != nil {
		if clause := existing.AsImportDeclaration().ImportClause; clause != nil {
			if named := clause.AsImportClause().NamedBindings; named != nil && ast.IsNamedImports(named) {
				namedImports = named
			}
		}
	}
	if namedImports != nil {
		for _, element := range namedImports.AsNamedImports().Elements.Nodes {
			if !element.IsTypeOnly() && element.PropertyNameOrName().Text() == name {
				return importEditResult{local: element.Name().Text()}, true
			}
		}
	}
	loadedModules := map[string]bool{}
	for _, declaration := range runtimeImports {
		specifier, _ := moduleSpecifierText(declaration)
		loadedModules[r.moduleKey(copy.fileName(), specifier)] = true
	}
	if existing == nil && !r.inertModule(canonical.source, canonical.fileName, loadedModules) {
		return importEditResult{}, false
	}
	local := name
	if bindingDeclared(source, name, removedDeclaration) {
		local = "shared" + capitalized(name)
		if nameUsed(source.AsNode(), local) {
			return importEditResult{}, false
		}
	}
	specifier := name
	if local != name {
		specifier = name + " as " + local
	}
	if namedImports != nil {
		elements := namedImports.AsNamedImports().Elements
		if len(elements.Nodes) > 0 {
			last := elements.Nodes[len(elements.Nodes)-1]
			multiline := strings.Contains(content[start(namedImports):namedImports.End()], "\n")
			trailingComma := elements.HasTrailingComma()
			if multiline {
				indentation := indentationAt(content, start(last))
				anchor := last.End()
				if trailingComma {
					anchor = strings.IndexByte(content[last.End():], ',') + last.End() + 1
				}
				inserted := newlineOf(content) + indentation + specifier
				if trailingComma {
					inserted += ","
				} else {
					inserted = "," + inserted
				}
				return importEditResult{local: local, edit: &sitefix.Edit{Start: anchor, End: anchor, NewText: inserted}}, true
			}
			return importEditResult{local: local, edit: &sitefix.Edit{Start: last.End(), End: last.End(), NewText: ", " + specifier}}, true
		}
	}
	quote := quoteOf(source)
	line := "import { " + specifier + " } from " + quote + r.relativeSpecifier(copy.fileName(), canonical.fileName, source) + quote + ";"
	if len(imports) == 0 {
		insertion := fixkit.NewImportInsertion(content, source, nil, []string{line})
		return importEditResult{local: local, edit: &insertion}, true
	}
	at := lineEnd(content, imports[len(imports)-1].End())
	return importEditResult{local: local, edit: &sitefix.Edit{Start: at, End: at, NewText: newlineOf(content) + line}}, true
}

// lineDeletion deletes whole lines from start, a line start, through the line holding last. A line-based fix cannot
// replace lines with nothing, since an empty replacement leaves one blank line, so the edit also spans a
// neighbouring line and keeps its text.
func lineDeletion(content string, from int, last int) sitefix.Edit {
	end := lineEnd(content, last)
	if from > 0 {
		step := 1
		if from >= 2 && content[from-2] == '\r' {
			step = 2
		}
		return sitefix.Edit{Start: from - step, End: end}
	}
	next := nextLineStart(content, end)
	if next >= len(content) {
		return sitefix.Edit{Start: 0, End: len(content)}
	}
	return sitefix.Edit{Start: 0, End: lineEnd(content, next), NewText: content[next:lineEnd(content, next)]}
}

// firstLeadingComment is ts.getLeadingCommentRanges(text, pos)?.[0].
func firstLeadingComment(content string, pos int) (ast.CommentRange, bool) {
	for comment := range scanner.GetLeadingCommentRanges(&ast.NodeFactory{}, content, pos) {
		return comment, true
	}
	return ast.CommentRange{}, false
}

// removal removes a whole top-level function with its leading comments and one surrounding blank line.
func removal(fn *ast.Node, source *ast.SourceFile) sitefix.Edit {
	content := source.Text()
	from := start(fn)
	if comment, ok := firstLeadingComment(content, fn.Pos()); ok {
		from = comment.Pos()
	}
	from = lineStart(content, from)
	before := slice(content, lineStart(content, max(0, from-1)), from)
	if from > 0 && blank(before) {
		from = lineStart(content, from-1)
	}
	return lineDeletion(content, from, fn.End())
}

// withInsertion adds an insertion to the edits; two edits at one offset apply in no defined order, so it joins the
// edit that starts where it does. False when it would fall inside another edit.
func withInsertion(edits []sitefix.Edit, insertion sitefix.Edit) ([]sitefix.Edit, bool) {
	joined := -1
	for index, edit := range edits {
		if edit.Start < insertion.Start && insertion.Start < edit.End {
			return nil, false
		}
		if joined < 0 && edit.Start == insertion.Start {
			joined = index
		}
	}
	result := append([]sitefix.Edit(nil), edits...)
	if joined < 0 {
		return append(result, insertion), true
	}
	result[joined].NewText = insertion.NewText + result[joined].NewText
	return result, true
}

var asyncPrefix = jsre.MustCompile(`^async\s+`, "")

// delegation replaces the copy's body with a call to the shared function. An async copy returns the shared promise
// itself.
func delegation(copy *duplicateSite, local string) ([]sitefix.Edit, bool) {
	fn := copy.fn
	content := copy.source.Text()
	newline := newlineOf(content)
	indentation := indentationAt(content, start(fn))
	statements := tsx.Statements(fn.Body())
	if len(statements) == 0 {
		panic(jsThrow{})
	}
	inner := indentationAt(content, start(statements[0]))
	if !strings.HasPrefix(inner, indentation) || inner == indentation {
		return nil, false
	}
	var arguments []string
	for _, parameter := range functionParameters(fn) {
		name, _ := parameterName(parameter)
		if parameter.AsParameterDeclaration().DotDotDotToken != nil {
			name = "..." + name
		}
		arguments = append(arguments, name)
	}
	body := fn.Body()
	edits := []sitefix.Edit{{
		Start:   start(body),
		End:     body.End(),
		NewText: "{" + newline + inner + "return " + local + "(" + strings.Join(arguments, ", ") + ");" + newline + indentation + "}",
	}}
	for _, modifier := range modifierNodes(fn) {
		if modifier.Kind == ast.KindAsyncKeyword {
			from := start(modifier)
			length := 0
			if match := asyncPrefix.Exec(content[from:]); match != nil {
				length = len(match.Groups[0])
			}
			edits = append(edits, sitefix.Edit{Start: from, End: from + length})
			break
		}
	}
	return edits, true
}

// bodyComments is every comment inside a function body, found through the trivia around each token getChildren
// lists.
func bodyComments(fn *ast.Node, source *ast.SourceFile) map[string]bool {
	content := source.Text()
	body := fn.Body()
	bodyStart := start(body)
	comments := map[string]bool{}
	collect := func(comment ast.CommentRange) {
		if comment.Pos() > bodyStart && comment.End() < body.End() {
			comments[jskit.Trim(content[comment.Pos():comment.End()])] = true
		}
	}
	factory := &ast.NodeFactory{}
	for _, position := range childBoundaries(source, body) {
		if position.leading {
			for comment := range scanner.GetLeadingCommentRanges(factory, content, position.offset) {
				collect(comment)
			}
		} else {
			for comment := range scanner.GetTrailingCommentRanges(factory, content, position.offset) {
				collect(comment)
			}
		}
	}
	return comments
}

// losesComments: replacing the copy's body would delete a comment the kept implementation does not repeat.
func losesComments(copy *duplicateSite, canonical *duplicateSite) bool {
	kept := bodyComments(canonical.fn, canonical.source)
	for comment := range bodyComments(copy.fn, copy.source) {
		if !kept[comment] {
			return true
		}
	}
	return false
}

// functionInFile is a named function declaration and the file that holds it.
type functionInFile struct {
	fn       *ast.Node
	source   *ast.SourceFile
	fileName string
}

func (r *run) rewriteCopy(copy *duplicateSite, canonical *duplicateSite) ([]sitefix.Edit, bool) {
	fn, source := copy.fn, copy.source
	if isGenerator(fn) || ast.IsAccessor(fn) || ast.IsConstructorDeclaration(fn) || !simpleParameters(fn) {
		return nil, false
	}
	if losesComments(copy, canonical) {
		return nil, false
	}
	name := canonical.fn.Name().Text()
	sameFile := copy.file == canonical.file
	removable := !sameFile && ast.IsFunctionDeclaration(fn) && ast.IsSourceFile(parent(fn)) && !exported(fn) &&
		fn.Name() != nil && fn.Name().Text() == name
	removed := fn.Body()
	if removable {
		removed = fn
	}
	if len(strandedImports(source, removed)) > 0 {
		return nil, false
	}
	if sameFile {
		if hasParameterNamed(fn, name) {
			return nil, false
		}
		return delegation(copy, name)
	}
	if !ast.IsExternalModule(source) {
		return nil, false
	}
	var removedDeclaration *ast.Node
	if removable {
		removedDeclaration = fn
	}
	imported, ok := r.importEdit(copy, &functionInFile{fn: canonical.fn, source: canonical.source, fileName: canonical.fileName()}, removedDeclaration)
	if !ok || hasParameterNamed(fn, imported.local) {
		return nil, false
	}
	var edits []sitefix.Edit
	if removable && imported.local == name {
		edits = []sitefix.Edit{removal(fn, source)}
	} else if edits, ok = delegation(copy, imported.local); !ok {
		return nil, false
	}
	if imported.edit == nil {
		return edits, true
	}
	return withInsertion(edits, *imported.edit)
}

var (
	trailingCommas = jsre.MustCompile(`^,\s*$`, "")
)

// strandedImportRemovals removes the imports only the replaced method body used; false when one cannot be removed on
// its own lines.
func strandedImportRemovals(source *ast.SourceFile, body *ast.Node) ([]sitefix.Edit, bool) {
	content := source.Text()
	var declarations []*ast.Node
	byDeclaration := map[*ast.Node][]*ast.Node{}
	for _, stranded := range strandedImports(source, body) {
		if _, seen := byDeclaration[stranded.declaration]; !seen {
			declarations = append(declarations, stranded.declaration)
		}
		byDeclaration[stranded.declaration] = append(byDeclaration[stranded.declaration], stranded.binding)
	}
	edits := []sitefix.Edit{}
	for _, declaration := range declarations {
		bindings := byDeclaration[declaration]
		declarationText := text(declaration)
		if commentMarker.MatchString(declarationText) || !ownsLines(declaration) {
			return nil, false
		}
		clause := declaration.AsImportDeclaration().ImportClause
		if clause == nil {
			return nil, false
		}
		named := clause.AsImportClause().NamedBindings
		var elements []*ast.Node
		if named != nil && ast.IsNamedImports(named) {
			elements = named.AsNamedImports().Elements.Nodes
		}
		total := len(elements)
		if clause.Name() != nil {
			total++
		}
		if named != nil && ast.IsNamespaceImport(named) {
			total++
		}
		if len(bindings) == total {
			edits = append(edits, lineDeletion(content, lineStart(content, start(declaration)), declaration.End()))
			continue
		}
		for _, binding := range bindings {
			if !ast.IsImportSpecifier(binding) {
				return nil, false
			}
		}
		if !strings.Contains(declarationText, "\n") && named != nil {
			var kept []string
			for _, element := range elements {
				if !slices.Contains(bindings, element) {
					kept = append(kept, text(element))
				}
			}
			edits = append(edits, sitefix.Edit{Start: start(named), End: named.End(), NewText: "{ " + strings.Join(kept, ", ") + " }"})
			continue
		}
		for _, element := range bindings {
			rest := content[element.End():lineEnd(content, element.End())]
			if !ownsLines(element) && !trailingCommas.Test(rest) {
				return nil, false
			}
			edits = append(edits, lineDeletion(content, lineStart(content, start(element)), element.End()))
		}
	}
	return edits, true
}

// leadingDoc is the text from the node's first leading comment to the node.
func leadingDoc(fn *ast.Node, source *ast.SourceFile) string {
	content := source.Text()
	if comment, ok := firstLeadingComment(content, fn.Pos()); ok {
		return slice(content, comment.Pos(), start(fn))
	}
	return ""
}

// jsThrow is the panic value of a builder where the JavaScript throws (and so builds no fix).
type jsThrow struct{}

// isRootedName: typescript-go only shares a syntax tree whose file name it would not rewrite.
func isRootedName(fileName string) bool {
	return tspath.IsRootedDiskPath(fileName) && tspath.NormalizePath(fileName) == fileName
}
