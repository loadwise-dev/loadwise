package maint

import (
	"strconv"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Removals for unused-import, unused-local-function and unused-local-variable.

const sharedLineNote = "Not applied: the statement shares its line with a comment or another statement that removing it would orphan."

// statementRemoval: a statement alone on its line goes together with one line break, so no blank line is left behind.
func statementRemoval(node *ast.Node) (sitefix.Edit, bool) {
	text := sourceOf(node).Text()
	nodeStart := start(node)
	lineBegin := lastIndexOfNewline(text, nodeStart-1) + 1
	nextBreak := indexOfNewline(text, node.End())
	lineFinish := len(text)
	if nextBreak != -1 {
		lineFinish = nextBreak
	}
	if !(blank(slice(text, lineBegin, nodeStart)) && blank(slice(text, node.End(), lineFinish))) {
		return sitefix.Edit{}, false
	}
	if lineBegin > 0 {
		breakStart := lineBegin - 1
		if lineBegin >= 2 && text[lineBegin-2] == '\r' {
			breakStart = lineBegin - 2
		}
		return sitefix.Edit{Start: breakStart, End: node.End()}, true
	}
	// Preserve the file's final terminator when this is its only statement.
	if nextBreak == len(text)-1 {
		end := nextBreak
		if nextBreak > 0 && text[nextBreak-1] == '\r' {
			end = nextBreak - 1
		}
		return sitefix.Edit{Start: nodeStart, End: end}, true
	}
	return sitefix.Edit{Start: nodeStart, End: node.End() + followingBreakLength(text[node.End():])}, true
}

// followingBreakLength is the length of /^[ \t]*\r?\n[ \t]*/ at the start of text, or 0.
func followingBreakLength(text string) int {
	offset := len(leadingIndentation(text))
	if offset < len(text) && text[offset] == '\r' {
		offset++
	}
	if offset >= len(text) || text[offset] != '\n' {
		return 0
	}
	offset++
	return offset + len(leadingIndentation(text[offset:]))
}

// importBindingAt: the binding a finding sits on, a named or namespace specifier or the default import's name.
func importBindingAt(node *ast.Node) *ast.Node {
	if specifier := tsx.FindAncestor(node, func(candidate *ast.Node) bool {
		return candidate.Kind == ast.KindImportSpecifier || candidate.Kind == ast.KindNamespaceImport
	}); specifier != nil {
		return specifier
	}
	if ast.IsIdentifier(node) && node.Parent != nil && node.Parent.Kind == ast.KindImportClause && node.Parent.Name() == node {
		return node
	}
	return nil
}

// fileUnusedAnchors caches unusedAnchorsOf per syntax tree: the findings of one file are judged against one set.
type fileUnusedAnchors struct {
	once    sync.Once
	anchors map[*ast.Node]bool
}

func (r *run) unusedAnchorsOf(source *ast.SourceFile, file string) map[*ast.Node]bool {
	state := r.fileState(source)
	state.unused.once.Do(func() {
		anchors := map[*ast.Node]bool{}
		for _, binding := range rootunused.UnusedImportBindings(source, &core.CompilerOptions{}) {
			line, character := tsx.ECMALineAndCharacter(source, start(binding.Anchor))
			if r.reportedUnusedImports[file+":"+strconv.Itoa(line+1)+":"+strconv.Itoa(character+1)] {
				anchors[binding.Anchor] = true
			}
		}
		state.unused.anchors = anchors
	})
	return state.unused.anchors
}

func (r *run) unusedImport(input sitefix.Input) *sitefix.Result {
	file, ok := input.Finding.Get("file").(string)
	if input.Node == nil || input.File == nil || input.File.Source == nil || !ok {
		return nil
	}
	target := importBindingAt(input.Node)
	if target == nil {
		return nil
	}
	declaration := tsx.FindAncestor(target, func(candidate *ast.Node) bool { return candidate.Kind == ast.KindImportDeclaration })
	if declaration == nil {
		return nil
	}
	unused := map[*ast.Node]bool{}
	location := file + ":" + templateValue(input.Finding.Get("line")) + ":" + templateValue(input.Finding.Get("column"))
	if r.reportedUnusedImports[location] {
		for anchor := range r.unusedAnchorsOf(input.File.Source, file) {
			unused[anchor] = true
		}
	}
	unused[target] = true
	return r.removeImportBindings(declaration, unused)
}

// keptClauseParts: what the clause keeps once its unused parts are gone.
func keptClauseParts(clause *ast.Node, unused map[*ast.Node]bool) []string {
	var parts []string
	if name := clause.Name(); name != nil && !unused[name] {
		parts = append(parts, name.Text())
	}
	named := clause.AsImportClause().NamedBindings
	if named == nil {
		return parts
	}
	if named.Kind == ast.KindNamespaceImport {
		if !unused[named] {
			parts = append(parts, text(named))
		}
		return parts
	}
	var kept []string
	for _, element := range named.Elements() {
		if !unused[element] {
			kept = append(kept, text(element))
		}
	}
	if len(kept) > 0 {
		parts = append(parts, "{ "+strings.Join(kept, ", ")+" }")
	}
	return parts
}

func clauseRewrite(clause *ast.Node, unused map[*ast.Node]bool) (sitefix.Edit, bool) {
	firstBinding := clause.Name()
	if firstBinding == nil {
		firstBinding = clause.AsImportClause().NamedBindings
	}
	if firstBinding == nil {
		return sitefix.Edit{}, false
	}
	return sitefix.Edit{Start: start(firstBinding), End: clause.End(), NewText: strings.Join(keptClauseParts(clause, unused), ", ")}, true
}

func (r *run) removeImportBindings(declaration *ast.Node, unused map[*ast.Node]bool) *sitefix.Result {
	clause := declaration.AsImportDeclaration().ImportClause
	if clause == nil {
		return nil
	}
	if len(keptClauseParts(clause, unused)) == 0 {
		removal, ok := r.unusedDeclarationRemoval(declaration)
		if !ok {
			return &sitefix.Result{Edits: []sitefix.Edit{}, Note: sharedLineNote}
		}
		if clause.IsTypeOnly() && !canDropTypeImport(sourceOf(declaration)) {
			// Preserve module scope for private bindings and global augmentations, even if
			// other type imports are removed in the same batch.
			removal = sitefix.Edit{Start: start(declaration), End: declaration.End(), NewText: "export {};"}
		}
		// Dropping a whole import also drops whatever running the module did, unless it only held types.
		result := &sitefix.Result{Edits: []sitefix.Edit{removal}, OmitWhyComment: true}
		if !clause.IsTypeOnly() {
			result.RequiresReview = true
			result.Note = `Removes the whole import. If the module is loaded for its side effects, keep it as a bare ` + "`import \"module\"`" + ` instead.`
		}
		return result
	}
	edit, ok := clauseRewrite(clause, unused)
	if !ok {
		return nil
	}
	// The rewrite regenerates the clause from its names, so a comment inside it would be lost.
	if hasCommentBetween(sourceOf(declaration).Text(), edit.Start, edit.End) {
		return &sitefix.Result{Edits: []sitefix.Edit{}, Note: "Not applied: the import clause contains comments that rewriting it would remove."}
	}
	named := clause.AsImportClause().NamedBindings
	if !clause.IsTypeOnly() && named != nil && named.Kind == ast.KindNamedImports && (clause.Name() == nil || unused[clause.Name()]) {
		elements := named.Elements()
		allGone, anyValue := true, false
		for _, element := range elements {
			if !(unused[element] || element.IsTypeOnly()) {
				allGone = false
			}
			if !element.IsTypeOnly() {
				anyValue = true
			}
		}
		if allGone && (clause.Name() != nil || anyValue) {
			return &sitefix.Result{
				Edits:          []sitefix.Edit{edit},
				RequiresReview: true,
				Note:           "Removes the last value binding. Depending on the transpiler, the module may stop running for its side effects.",
			}
		}
	}
	return &sitefix.Result{Edits: []sitefix.Edit{edit}, Note: "Removes only the unused name from the import."}
}

// pureInitializer: a simple identifier still needs a separate check for a potentially observable read.
func pureInitializer(initializer *ast.Node) bool {
	if initializer == nil {
		return true
	}
	if initializer.Kind == ast.KindPrefixUnaryExpression {
		return initializer.AsPrefixUnaryExpression().Operand.Kind == ast.KindNumericLiteral
	}
	switch initializer.Kind {
	case ast.KindNumericLiteral, ast.KindBigIntLiteral, ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral,
		ast.KindRegularExpressionLiteral, ast.KindIdentifier, ast.KindArrowFunction, ast.KindFunctionExpression,
		ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
		return true
	}
	return false
}

func literalInitializer(initializer *ast.Node) bool {
	switch initializer.Kind {
	case ast.KindIdentifier, ast.KindRegularExpressionLiteral, ast.KindArrowFunction, ast.KindFunctionExpression:
		return false
	}
	return pureInitializer(initializer)
}

// mayAssertType: `const check: Expected = value;` can exist only to make the compiler test assignability.
func mayAssertType(declaration *ast.Node) bool {
	initializer := tsx.Unreparse(declaration.Initializer())
	return tsx.DeclaredType(declaration) != nil && initializer != nil && !literalInitializer(initializer)
}

func onlyStatementOf(declaration *ast.Node) *ast.Node {
	list := parent(declaration)
	if list == nil {
		return nil
	}
	statement := parent(list)
	if statement == nil || statement.Kind != ast.KindVariableStatement || len(declarationsOf(statement)) != 1 {
		return nil
	}
	switch container := parent(statement); container.Kind {
	case ast.KindBlock, ast.KindSourceFile, ast.KindCaseClause:
		return statement
	}
	return nil
}

func readsParameter(statement *ast.Node, name string) bool {
	scope := parent(statement)
	if scope.Kind != ast.KindBlock || !ast.IsFunctionLike(parent(scope)) {
		return false
	}
	for _, parameter := range tsx.Parameters(parent(scope)) {
		if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == name {
			return true
		}
	}
	return false
}

func (r *run) unusedLocalVariable(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	declaration := tsx.FindAncestor(node, ast.IsVariableDeclaration)
	if declaration == nil {
		return nil
	}
	statement := onlyStatementOf(declaration)
	initializer := tsx.Unreparse(declaration.Initializer())
	if !ast.IsIdentifier(declaration.Name()) || declaration.Name() != node || statement == nil || !pureInitializer(initializer) {
		return nil
	}
	removal, ok := r.unusedDeclarationRemoval(statement)
	if !ok {
		return &sitefix.Result{Edits: []sitefix.Edit{}, Note: sharedLineNote}
	}
	if mayAssertType(declaration) {
		return &sitefix.Result{
			Edits:          []sitefix.Edit{removal},
			RequiresReview: true,
			Note:           "The type annotation may be a compile-time check that the value is assignable to it, as in type tests. Removing the variable drops that check; keep it if it is one.",
		}
	}
	// `const unused = register;` can be the only reference that keeps a value import from being elided.
	if initializer != nil {
		mayElide, mayTurnModuleIntoScript := functionRemovalRisks(initializer, input.File.Source)
		if mayTurnModuleIntoScript {
			return nil
		}
		if mayElide {
			return &sitefix.Result{
				Edits:          []sitefix.Edit{removal},
				RequiresReview: true,
				Note:           "Removing this variable may elide an import or JSX runtime dependency and skip the imported module’s side effects.",
			}
		}
	}
	if initializer != nil && ast.IsIdentifier(initializer) && !readsParameter(statement, initializer.Text()) {
		return &sitefix.Result{
			Edits:          []sitefix.Edit{removal},
			RequiresReview: true,
			Note:           "Reading the identifier may invoke a global getter or throw if the binding is missing or uninitialized.",
		}
	}
	return &sitefix.Result{Edits: []sitefix.Edit{removal}, Note: "Removes a variable that is never read; its initializer has no side effects."}
}

var typeScriptSource = regexp.MustCompile(`(?i)\.[cm]?tsx?$`)

func mayEraseStatement(statement *ast.Node) bool {
	switch statement.Kind {
	case ast.KindInterfaceDeclaration, ast.KindTypeAliasDeclaration, ast.KindImportEqualsDeclaration, ast.KindExportDeclaration,
		ast.KindModuleDeclaration, ast.KindEnumDeclaration:
		return true
	case ast.KindFunctionDeclaration:
		if statement.Body() == nil {
			return true
		}
	}
	return tsx.HasModifier(statement, ast.KindDeclareKeyword)
}

// asiContinuation is /^(?:[([`/+\-<]|(?:as|satisfies)\b)/.
var asiContinuation = regexp.MustCompile(`^(?:[(\[` + "`" + `/+\-<]|(?:as|satisfies)\b)`)

func boundariesIn(scope *ast.Node, state *fileState) map[*ast.Node]bool {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	if cached, ok := state.boundaries[scope]; ok {
		return cached
	}
	boundaries := map[*ast.Node]bool{}
	typed := typeScriptSource.MatchString(sourceOf(scope).FileName())
	needsBoundary := false
	// Look past whole runs of declarations, which can be erased by TypeScript or removed together by Loadwise.
	statements := tsx.Statements(scope)
	for index := len(statements) - 1; index >= 0; index-- {
		statement := statements[index]
		if statement.Kind == ast.KindVariableStatement || statement.Kind == ast.KindFunctionDeclaration ||
			(statement.Kind == ast.KindImportDeclaration && statement.AsImportDeclaration().ImportClause != nil) ||
			(typed && mayEraseStatement(statement)) {
			if needsBoundary {
				boundaries[statement] = true
			}
			continue
		}
		// Strings might enter the directive prologue. Some other expressions can join the preceding line via ASI.
		needsBoundary = statement.Kind == ast.KindExpressionStatement &&
			(statement.Expression().Kind == ast.KindStringLiteral || asiContinuation.MatchString(text(statement)))
	}
	if state.boundaries == nil {
		state.boundaries = map[*ast.Node]map[*ast.Node]bool{}
	}
	state.boundaries[scope] = boundaries
	return boundaries
}

// unusedDeclarationRemoval keeps an ASI boundary (`;`) where removing the statement would let the next line join
// the previous one.
func (r *run) unusedDeclarationRemoval(declaration *ast.Node) (sitefix.Edit, bool) {
	removal, ok := statementRemoval(declaration)
	if !ok {
		return sitefix.Edit{}, false
	}
	scope := parent(declaration)
	switch scope.Kind {
	case ast.KindBlock, ast.KindSourceFile, ast.KindCaseClause:
		if boundariesIn(scope, r.fileState(sourceOf(declaration)))[declaration] {
			return sitefix.Edit{Start: start(declaration), End: declaration.End(), NewText: ";"}, true
		}
	}
	return removal, true
}

func hasDurableModuleMarker(source *ast.SourceFile) bool {
	// Use only markers that do not expose bindings another unused-code fix could remove.
	for _, statement := range tsx.Statements(source.AsNode()) {
		if statement.Kind == ast.KindImportDeclaration && statement.AsImportDeclaration().ImportClause == nil {
			return true
		}
		if statement.Kind == ast.KindExportDeclaration {
			export := statement.AsExportDeclaration()
			if !export.IsTypeOnly && export.ModuleSpecifier == nil && export.ExportClause != nil &&
				export.ExportClause.Kind == ast.KindNamedExports && len(export.ExportClause.Elements()) == 0 {
				return true
			}
		}
	}
	return false
}

func canDropTypeImport(source *ast.SourceFile) bool {
	if hasDurableModuleMarker(source) {
		return true
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(statement) || tsx.HasModifier(statement, ast.KindExportKeyword) {
			return true
		}
	}
	// Variable and function removal both keep import.meta in a file without a durable marker.
	if source.AsNode().LoadFlags()&ast.NodeFlagsPossiblyContainsImportMeta == 0 {
		return false
	}
	containsImportMeta := false
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if ast.IsImportMeta(node) {
			containsImportMeta = true
		}
	})
	return containsImportMeta
}

// functionRemovalRisks: removed is the code a fix deletes, a function declaration or a variable's initializer.
func functionRemovalRisks(removed *ast.Node, source *ast.SourceFile) (mayElideImport bool, mayTurnModuleIntoScript bool) {
	typescript := typeScriptSource.MatchString(source.FileName())
	names := map[string]bool{}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if statement.Kind == ast.KindImportEqualsDeclaration && !statement.IsTypeOnly() {
			names[statement.Name().Text()] = true
		}
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		if clause := statement.AsImportDeclaration().ImportClause; clause != nil && clause.IsTypeOnly() {
			continue
		}
		for _, binding := range rootunused.ImportBindingsOf(statement) {
			if binding.Anchor.Kind != ast.KindImportSpecifier || !binding.Anchor.IsTypeOnly() {
				names[binding.Name] = true
			}
		}
	}
	containsImportMeta := false
	maintanalysis.WalkNodes(removed, func(node *ast.Node) {
		switch node.Kind {
		case ast.KindJsxElement, ast.KindJsxSelfClosingElement, ast.KindJsxFragment:
			mayElideImport = true
		case ast.KindIdentifier:
			if typescript && names[node.Text()] {
				mayElideImport = true
			}
		case ast.KindMetaProperty:
			if node.AsMetaProperty().KeywordToken == ast.KindImportKeyword {
				containsImportMeta = true
			}
		}
	})
	return mayElideImport, containsImportMeta && !hasDurableModuleMarker(source)
}

func (r *run) unusedLocalFunction(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	declaration := tsx.FindAncestor(node, ast.IsFunctionDeclaration)
	if declaration == nil || declaration.Name() != node || declaration.Body() == nil {
		return nil
	}
	declarationStart := start(declaration)
	if hasCommentBetween(input.File.Source.Text(), declaration.Pos(), declarationStart) {
		return &sitefix.Result{Edits: []sitefix.Edit{}, Note: "Not applied: check the comment attached to this declaration before removing it."}
	}
	edit, ok := r.unusedDeclarationRemoval(declaration)
	if !ok {
		return &sitefix.Result{Edits: []sitefix.Edit{}, Note: sharedLineNote}
	}
	mayElideImport, mayTurnModuleIntoScript := functionRemovalRisks(declaration, input.File.Source)
	// A batch of edits could remove every import.meta use. Without a durable marker, keep these declarations.
	if mayTurnModuleIntoScript {
		return &sitefix.Result{Edits: []sitefix.Edit{}, Note: "Not applied: removing this import.meta could turn the module into a script."}
	}
	if mayElideImport {
		return &sitefix.Result{
			Edits:          []sitefix.Edit{edit},
			OmitWhyComment: true,
			RequiresReview: true,
			Note:           "Removing this function may elide an import or JSX runtime dependency and skip the imported module’s side effects.",
		}
	}
	return &sitefix.Result{Edits: []sitefix.Edit{edit}, OmitWhyComment: true, Note: "Removes a private function with no references."}
}
