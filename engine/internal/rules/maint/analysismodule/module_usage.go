package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// A bundler query such as `?worker` or `?url` chooses how a file loads; the file is the same one.
	projectSpecifierQuery = jsre.MustCompile(`^(\.\.?\/|[@~]\/|\$[\w-]*\/|#)([^?]*)\?.*$`, "s")
	nodeShebang           = jsre.MustCompile(`^#![ \t]*(?:\/[^\s]*\/env[ \t]+(?:-S[ \t]+)?node|\/(?:[^/\s]+\/)*node)(?=[ \t\r\n]|$)`, "")
	reflectionText        = jsre.MustCompile(`\b(?:module|exports|require|eval|Function)\b|\bimport\s*\(`, "")
	typescriptFileName    = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
	jsonFileName          = jsre.MustCompile(`\.json$`, "i")
	referencePathHead     = jsre.MustCompile(`^\.{0,2}\/`, "")
	exportLinePattern     = jsre.MustCompile(`^\s*export (?:type|interface|const|function)\s`, "")
	trailingLineBreak     = jsre.MustCompile(`\r?\n$|\r$`, "")
	exportPrefixPattern   = jsre.MustCompile(`^(\s*)export `, "")
	moduleLineBreak       = jsre.MustCompile(`\r?\n`, "")
)

// A filename passed to new URL resolves beside import.meta.url even without "./".
// Keep this separate from bare import specifiers, which can name packages.
func siblingWorkerURL(node *ast.Node) *ast.Node {
	constructor := node.Expression()
	if !ast.IsIdentifier(constructor) || constructor.Text() != "Worker" || len(tsx.Arguments(node)) == 0 {
		return nil
	}
	url := tsx.Arguments(node)[0]
	if !ast.IsNewExpression(url) || !ast.IsIdentifier(url.Expression()) || url.Expression().Text() != "URL" {
		return nil
	}
	args := tsx.Arguments(url)
	if len(args) != 2 || !ast.IsStringLiteralLike(args[0]) || !maintanalysis.IsImportMetaUrl(args[1]) ||
		strings.Contains(args[0].Text(), "/") || !sourcePath.Test(args[0].Text()) ||
		architecture.IsLoaderShadowed(constructor) || architecture.IsLoaderShadowed(url.Expression()) {
		return nil
	}
	return args[0]
}

func withoutBundlerQuery(specifier string) string {
	if !strings.Contains(specifier, "?") {
		return specifier
	}
	return projectSpecifierQuery.Replace(specifier, func(match *jsre.Match) string {
		return match.Groups[1] + match.Groups[2]
	})
}

var reflectionNames = map[string]bool{"module": true, "exports": true, "require": true, "eval": true, "Function": true}

// privateExportCandidate is a top-level declaration the scan may make private, with what it needs to decide.
type privateExportCandidate struct {
	statement     *ast.Node
	name          *ast.Node
	kind          string
	locallyUsed   bool
	needsCompiler bool
}

// forwardedTypeRemoval is the import and the re-export of one forwarded type, as the change that removes both.
type forwardedTypeRemoval struct {
	name   string
	line   int
	before string
	after  string
}

// destructuredImportNames: destructuring a require or an awaited import reads only the named keys. Any other shape, a
// rest element, a computed key or a `default` key (which can stand for a CommonJS module's whole
// exports) uses the whole module. Awaiting the import also calls an exported `then`.
func destructuredImportNames(call *ast.Node) model.ImportedNames {
	all := model.ImportedNames{All: true}
	dynamic := call.Expression().Kind == ast.KindImportKeyword
	parent := tsx.Parent(call)
	if dynamic && (parent == nil || !ast.IsAwaitExpression(parent)) {
		return all
	}
	declaration := parent
	awaitsActual := parent != nil && ast.IsAwaitExpression(parent) && loadsActualModule(call.Expression())
	if dynamic || awaitsActual {
		declaration = tsx.Parent(parent)
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsObjectBindingPattern(declaration.Name()) {
		return all
	}
	names := []string{}
	if dynamic {
		names = append(names, "then")
	}
	for _, element := range declaration.Name().AsBindingPattern().Elements.Nodes {
		key := element.PropertyNameOrName()
		if element.AsBindingElement().DotDotDotToken != nil || !(ast.IsIdentifier(key) || ast.IsStringLiteral(key)) || key.Text() == "default" {
			return all
		}
		names = append(names, key.Text())
	}
	return model.ImportedNames{Names: names}
}

// declaredInitializer is the initializer of the variable named local, when this statement declares one with it.
func declaredInitializer(statement *ast.Node, local string) *ast.Node {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == local {
			return declaration.Initializer()
		}
	}
	return nil
}

// exportedThen: the local function behind an exported `then`: `export function then`, `export const then = function`
// or `export { run as then }`. Returns nil when the TS returns undefined.
func exportedThen(statements []*ast.Node) *ast.Node {
	local := "then"
	for _, statement := range statements {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		data := statement.AsExportDeclaration()
		if data.ModuleSpecifier != nil || data.ExportClause == nil || !ast.IsNamedExports(data.ExportClause) {
			continue
		}
		for _, element := range data.ExportClause.AsNamedExports().Elements.Nodes {
			if element.Name().Text() == "then" {
				local = element.PropertyNameOrName().Text()
				break
			}
		}
	}
	for _, statement := range statements {
		// An overloaded `then` lists its body-less signatures before the implementation.
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && statement.Name().Text() == local && statement.Body() != nil {
			return statement
		}
		if !ast.IsVariableStatement(statement) {
			continue
		}
		if initializer := declaredInitializer(statement, local); initializer != nil {
			return initializer
		}
	}
	return nil
}

// readsNamespaceThis: awaiting `import()` calls an exported `then` with the module namespace as `this`, so a `then` that
// reads `this` can reach every export. Arrow functions take `this` from the module, which is undefined, and
// nested functions, methods, accessors and classes bind their own.
func readsNamespaceThis(then *ast.Node) bool {
	if !ast.IsFunctionDeclaration(then) && !ast.IsFunctionExpression(then) {
		return false
	}
	// An explicit stack keeps operator chains thousands deep off the call stack.
	pending := []*ast.Node{}
	if then.Body() != nil {
		pending = append(pending, then.Body())
	}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if node.Kind == ast.KindThisKeyword {
			return true
		}
		if (ast.IsFunctionLike(node) && !ast.IsArrowFunction(node)) || ast.IsClassLike(node) {
			continue
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	return false
}

func thenReadsModule(statements []*ast.Node, exports []model.ExportedName) bool {
	hasThen := false
	for _, exported := range exports {
		if exported.Name == "then" {
			hasThen = true
			break
		}
	}
	if !hasThen {
		return false
	}
	then := exportedThen(statements)
	return then != nil && readsNamespaceThis(then)
}

func mayReflectModule(node *ast.Node) bool {
	if ast.IsIdentifier(node) {
		return reflectionNames[node.Text()]
	}
	if ast.IsStringTextContainingNode(node) {
		return reflectionText.Test(node.Text())
	}
	return ast.IsCallExpression(node) && node.Expression().Kind == ast.KindImportKeyword
}

// stableModuleMarker: binding imports and locally forwarded types may disappear together in a batch.
func stableModuleMarker(statement *ast.Node) bool {
	if ast.IsImportDeclaration(statement) {
		return statement.AsImportDeclaration().ImportClause == nil
	}
	if !ast.IsExportDeclaration(statement) {
		return ast.IsExportAssignment(statement)
	}
	data := statement.AsExportDeclaration()
	clause := data.ExportClause
	if data.ModuleSpecifier != nil || clause == nil || !ast.IsNamedExports(clause) || len(clause.AsNamedExports().Elements.Nodes) != 1 {
		return true
	}
	return !data.IsTypeOnly && !clause.AsNamedExports().Elements.Nodes[0].IsTypeOnly()
}

// privateExportCandidates: keep at least one module marker after a batch removes several exports from the same file.
func privateExportCandidates(sourceFile *ast.SourceFile, file string) *jskit.Map[string, *privateExportCandidate] {
	candidates := jskit.NewMap[string, *privateExportCandidate]()
	if sourceFile.IsDeclarationFile || !typescriptFileName.Test(file) {
		return candidates
	}
	statements := tsx.Statements(sourceFile.AsNode())
	hasOtherMarker := false
	for _, statement := range statements {
		if stableModuleMarker(statement) {
			hasOtherMarker = true
			break
		}
	}
	exports := []*ast.Node{}
	for _, statement := range statements {
		if tsx.HasModifier(statement, ast.KindExportKeyword) {
			exports = append(exports, statement)
		}
	}
	var anchor *ast.Node
	if !hasOtherMarker {
		for index := len(exports) - 1; index >= 0; index-- {
			if !ast.IsInterfaceDeclaration(exports[index]) && !ast.IsTypeAliasDeclaration(exports[index]) {
				anchor = exports[index]
				break
			}
		}
		if anchor == nil {
			return candidates
		}
	}
	for _, statement := range exports {
		modifierCount := -1
		if statement.Modifiers() != nil {
			modifierCount = len(statement.Modifiers().Nodes)
		}
		if statement == anchor || modifierCount != 1 {
			continue
		}
		var name *ast.Node
		kind := ""
		if ast.IsTypeAliasDeclaration(statement) || ast.IsInterfaceDeclaration(statement) {
			name = statement.Name()
			kind = "type"
		} else if ast.IsFunctionDeclaration(statement) && statement.Body() != nil && statement.AsFunctionDeclaration().AsteriskToken == nil {
			name = statement.Name()
			kind = "function"
		} else if ast.IsVariableStatement(statement) && statement.AsVariableStatement().DeclarationList.LoadFlags()&ast.NodeFlagsConst != 0 {
			declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
			if len(declarations) != 1 || declarations[0].Initializer() == nil || !architecture.NumericConstant(declarations[0].Initializer()) {
				continue
			}
			name = declarations[0].Name()
			kind = "constant"
		}
		if name != nil && kind != "" && ast.IsIdentifier(name) {
			candidates.Set(name.Text(), &privateExportCandidate{statement: statement, name: name, kind: kind})
		}
	}
	return candidates
}

func ownsLines(sourceFile *ast.SourceFile, node *ast.Node) bool {
	text := sourceFile.Text()
	start := tsx.Start(sourceFile, node)
	lineEnd := strings.Index(text[node.End():], "\n")
	if lineEnd != -1 {
		lineEnd += node.End()
	}
	// text.lastIndexOf('\n', start - 1) treats a negative start as 0.
	searchEnd := max(start-1, 0) + 1
	lineStart := strings.LastIndex(text[:min(searchEnd, len(text))], "\n") + 1
	endOfLine := len(text)
	if lineEnd != -1 {
		endOfLine = lineEnd
	}
	if jskit.Trim(text[lineStart:start]) != "" || jskit.Trim(text[node.End():endOfLine]) != "" {
		return false
	}
	for range scanner.GetLeadingCommentRanges(nil, text, node.Pos()) {
		return false
	}
	return true
}

// lineAt is `lines[row]` with an out-of-range row reading as empty, which `?.trim()` makes falsy.
func lineAt(lines []string, row int) string {
	if row < 0 || row >= len(lines) {
		return ""
	}
	return lines[row]
}

func keptLines(span []string, first int, removed map[int]bool) []string {
	kept := []string{}
	for index, line := range span {
		if !removed[first+index] {
			kept = append(kept, line)
		}
	}
	return kept
}

// typeReexportRemoval: `export type { Name };` forwarding an `import type { Name }` that nothing else in the file uses.
// Removing both is one change over the lines from the import to the re-export, so only imports may
// sit between them. ok is false where the TS returns undefined.
func typeReexportRemoval(sourceFile *ast.SourceFile, statement *ast.Node) (forwardedTypeRemoval, bool) {
	none := forwardedTypeRemoval{}
	data := statement.AsExportDeclaration()
	clause := data.ExportClause
	if data.ModuleSpecifier != nil || clause == nil || !ast.IsNamedExports(clause) || len(clause.AsNamedExports().Elements.Nodes) != 1 {
		return none, false
	}
	element := clause.AsNamedExports().Elements.Nodes[0]
	if element.PropertyName() != nil || !(data.IsTypeOnly || element.IsTypeOnly()) {
		return none, false
	}
	name := element.Name().Text()
	statements := tsx.Statements(sourceFile.AsNode())
	exportIndex := -1
	for index, item := range statements {
		if item == statement {
			exportIndex = index
			break
		}
	}
	importIndex := -1
	for index, item := range statements {
		if !ast.IsImportDeclaration(item) {
			continue
		}
		importClause := item.AsImportDeclaration().ImportClause
		if importClause == nil || importClause.AsImportClause().NamedBindings == nil || !ast.IsNamedImports(importClause.AsImportClause().NamedBindings) {
			continue
		}
		matched := false
		for _, binding := range importClause.AsImportClause().NamedBindings.AsNamedImports().Elements.Nodes {
			if binding.Name().Text() == name {
				matched = true
				break
			}
		}
		if matched {
			importIndex = index
			break
		}
	}
	if importIndex < 0 || importIndex > exportIndex {
		return none, false
	}
	declaration := statements[importIndex]
	importClause := declaration.AsImportDeclaration().ImportClause
	// `import type` is always erased, so removing it cannot change which modules load.
	if importClause == nil ||
		!importClause.IsTypeOnly() ||
		importClause.AsImportClause().Name() != nil ||
		importClause.AsImportClause().NamedBindings == nil ||
		!ast.IsNamedImports(importClause.AsImportClause().NamedBindings) ||
		len(importClause.AsImportClause().NamedBindings.AsNamedImports().Elements.Nodes) != 1 ||
		importClause.AsImportClause().NamedBindings.AsNamedImports().Elements.Nodes[0].PropertyName() != nil {
		return none, false
	}
	for _, between := range statements[importIndex+1 : exportIndex] {
		if !ast.IsImportDeclaration(between) {
			return none, false
		}
	}
	if !ownsLines(sourceFile, declaration) || !ownsLines(sourceFile, statement) {
		return none, false
	}
	usedElsewhere := false
	inside := func(node *ast.Node, owner *ast.Node) bool {
		return node.Pos() >= owner.Pos() && node.End() <= owner.End()
	}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == name && !inside(node, declaration) && !inside(node, statement) {
			usedElsewhere = true
		}
	})
	// Without a stable marker, privateExportCandidates always reserves a value export.
	marker := false
	for _, item := range statements {
		if stableModuleMarker(item) ||
			(tsx.HasModifier(item, ast.KindExportKeyword) && !ast.IsInterfaceDeclaration(item) && !ast.IsTypeAliasDeclaration(item)) {
			marker = true
			break
		}
	}
	if usedElsewhere || !marker {
		return none, false
	}
	lines := moduleLineBreak.Split(sourceFile.Text())
	rowOf := func(offset int) int { return tsx.ECMALine(sourceFile, offset) }
	first := rowOf(tsx.Start(sourceFile, declaration))
	exportRow := rowOf(tsx.Start(sourceFile, statement))
	exportEndRow := rowOf(statement.End())
	removed := map[int]bool{}
	last := 0
	for row := first; row <= rowOf(declaration.End()); row++ {
		removed[row] = true
		last = max(last, row)
	}
	for row := exportRow; row <= exportEndRow; row++ {
		removed[row] = true
		last = max(last, row)
	}
	// Keep one blank line where the re-export sat between two.
	if jskit.Trim(lineAt(lines, exportRow-1)) == "" && jskit.Trim(lineAt(lines, exportEndRow+1)) == "" && exportEndRow+1 < len(lines) {
		removed[exportEndRow+1] = true
		last = max(last, exportEndRow+1)
	}
	// A line change needs at least one remaining line, so include an adjacent line unchanged.
	if last+1 < len(lines) {
		last++
	}
	span := jskit.SliceLines(lines, first, last+1)
	kept := keptLines(span, first, removed)
	if len(kept) == 0 && first > 0 {
		first--
		span = jskit.SliceLines(lines, first, last+1)
		kept = keptLines(span, first, removed)
	}
	if len(kept) == 0 {
		return none, false
	}
	return forwardedTypeRemoval{name: name, line: first + 1, before: strings.Join(span, "\n"), after: strings.Join(kept, "\n")}, true
}

// privateTypeUse: an inferred public return type can expose even a type used in a local variable (TS4053).
// An explicit return annotation bounds what escapes the function. Parameters are part of
// the signature itself, so accept them only on a private method with that same bound.
func privateTypeUse(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	if !ast.IsTypeReferenceNode(parent) || parent.AsTypeReferenceNode().TypeName != identifier {
		return false
	}
	for node := parent; tsx.Parent(node) != nil; node = tsx.Parent(node) {
		function := tsx.Parent(node)
		if !ast.IsFunctionLike(function) {
			continue
		}
		if tsx.DeclaredType(function) == nil {
			continue
		}
		if function.Body() == node {
			return true
		}
		if ast.IsMethodDeclaration(function) && tsx.HasModifier(function, ast.KindPrivateKeyword) && slices.Contains(tsx.Parameters(function), node) {
			return true
		}
	}
	return false
}

func inspectPrivateExportUse(candidates *jskit.Map[string, *privateExportCandidate], identifier *ast.Node) {
	candidate, known := candidates.Get(identifier.Text())
	if !known || identifier == candidate.name {
		return
	}
	parent := tsx.Parent(identifier)
	var eligible bool
	switch candidate.kind {
	case "type":
		eligible = ast.IsTypeReferenceNode(parent) && parent.AsTypeReferenceNode().TypeName == identifier
		if eligible && !privateTypeUse(identifier) {
			candidate.needsCompiler = true
		}
	case "function":
		eligible = ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == identifier
	default:
		eligible = ast.IsTemplateSpan(parent) ||
			(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == identifier) ||
			(ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind < ast.KindFirstAssignment)
	}
	if !eligible {
		candidates.Delete(identifier.Text())
	} else if identifier.Pos() < candidate.statement.Pos() || identifier.Pos() >= candidate.statement.End() {
		candidate.locallyUsed = true
	}
}

// hasTopLevelCliFailureHandler: a documented path alone is not evidence that a module is run directly.
// An immediate top-level invocation with its own process failure handler also signals a CLI.
func hasTopLevelCliFailureHandler(statement *ast.Node) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	call := tsx.Unreparse(statement.Expression())
	if !ast.IsCallExpression(call) {
		return false
	}
	expression := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(expression) ||
		expression.Name().Text() != "catch" ||
		!ast.IsCallExpression(tsx.Unreparse(expression.Expression())) {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	handler := arguments[0]
	if !(ast.IsArrowFunction(handler) || ast.IsFunctionExpression(handler)) || !ast.IsBlock(handler.Body()) {
		return false
	}
	for _, step := range tsx.Statements(handler.Body()) {
		if !ast.IsExpressionStatement(step) {
			continue
		}
		binary := tsx.Unreparse(step.Expression())
		if !ast.IsBinaryExpression(binary) {
			continue
		}
		left := tsx.Unreparse(binary.AsBinaryExpression().Left)
		right := tsx.Unreparse(binary.AsBinaryExpression().Right)
		if binary.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken || !ast.IsNumericLiteral(right) {
			continue
		}
		if number, valid := jskit.ToNumber(right.Text()); !valid || !(number > 0) {
			continue
		}
		if ast.IsPropertyAccessExpression(left) &&
			left.Name().Text() == "exitCode" &&
			ast.IsIdentifier(tsx.Unreparse(left.Expression())) &&
			tsx.Unreparse(left.Expression()).Text() == "process" {
			return true
		}
	}
	return false
}

// addReferencedFileImports: a `/// <reference path>` in a declaration file loads the file it names, like an import of
// everything it exports.
func addReferencedFileImports(sourceFile *ast.SourceFile, file string, resolve model.SpecifierResolver, usage *model.ModuleUsage) {
	for _, reference := range sourceFile.ReferencedFiles {
		specifier := reference.FileName
		if !referencePathHead.Test(specifier) {
			specifier = "./" + specifier
		}
		resolved, found := resolve(specifier, sourceFile.FileName(), nil, nil)
		if found && resolved != "" && resolved != file {
			usage.Imports = append(usage.Imports, model.ModuleImport{To: resolved, Names: model.ImportedNames{All: true}, ExplicitPlatform: namesPlatform(specifier, resolved)})
		}
	}
}

// loadsActualModule is jest.requireActual or vi.importActual, which load the real module beside a mock.
func loadsActualModule(callee *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(callee.Expression()) {
		return false
	}
	name, runner := callee.Name().Text(), callee.Expression().Text()
	return name == "requireActual" && runner == "jest" || name == "importActual" && (runner == "vi" || runner == "vitest")
}

// scriptPattern is a pattern for the scripts of a named folder, or for those with a kind in their name, such as
// `**/*.worker.js`.
var scriptPattern = regexp.MustCompile(`^(?:[\w@./-]*\w/[^\s*]*\*\S*|(?:[\w@./*-]*/)?\*[.-][A-Za-z][\w-]*)(?:\.[cm]?[jt]sx?|\.?\{\S*\})$`)

// isBundlerPattern is whether the text is a pattern of import.meta.glob, whose files are already found.
func isBundlerPattern(text *ast.Node) bool {
	node := tsx.Parent(text)
	if ast.IsArrayLiteralExpression(node) {
		node = tsx.Parent(node)
	}
	return ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
		ast.IsMetaProperty(node.Expression().Expression())
}

// The nodes that can load or declare a module, or hold a pattern of files.
var (
	moduleLoadKinds = []ast.Kind{
		ast.KindCallExpression, ast.KindNewExpression, ast.KindImportType, ast.KindModuleDeclaration, ast.KindImportDeclaration,
		ast.KindExportDeclaration, ast.KindImportEqualsDeclaration, ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral,
		ast.KindTemplateHead, ast.KindTemplateMiddle, ast.KindTemplateTail,
	}
	moduleUseKinds        = maintanalysis.KindsOf(moduleLoadKinds...)
	moduleUseAndNameKinds = maintanalysis.KindsOf(append([]ast.Kind{ast.KindIdentifier}, moduleLoadKinds...)...)
	everyKind             = maintanalysis.EveryKind()
)

// collectModuleUsage reads what one file exports and which names of which resolved project files it uses.
// resolver.OptionsFor may be nil.
func collectModuleUsage(sourceFile *ast.SourceFile, file string, resolver model.ModuleResolver) model.ModuleUsage {
	return moduleUsageOf(maintanalysis.ReadSource(sourceFile), file, resolver)
}

// moduleUsageOf is collectModuleUsage for a caller whose other checks share the reading.
func moduleUsageOf(reading *maintanalysis.SourceReading, file string, resolver model.ModuleResolver) model.ModuleUsage {
	sourceFile := reading.Source
	resolve := resolver.Resolve
	statements := tsx.Statements(sourceFile.AsNode())
	usage := model.ModuleUsage{
		Executable: strings.HasPrefix(sourceFile.Text(), "#!") && nodeShebang.Test(sourceFile.Text()),
		Exports:    []model.ExportedName{},
		DeclarationUsage: model.DeclarationUsage{
			Imports:                 []model.ModuleImport{},
			Reexports:               []model.ModuleReexport{},
			Unresolved:              []model.UnresolvedImport{},
			UncertainTypeImports:    []model.UncertainTypeImport{},
			UncertainRuntimeImports: []string{},
		},
		DynamicUnresolved: []model.DynamicLoadSite{},
	}
	for _, statement := range statements {
		if hasTopLevelCliFailureHandler(statement) {
			usage.ReportsCliFailure = true
			break
		}
	}
	allNames := model.ImportedNames{All: true}

	position := func(node *ast.Node) (int, int) {
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
		return line + 1, character + 1
	}
	exportedAt := func(name string, node *ast.Node) model.ExportedName {
		line, column := position(node)
		return model.ExportedName{Name: name, Line: line, Column: column}
	}
	dynamicSiteAt := func(node *ast.Node) model.DynamicLoadSite {
		line, column := position(node)
		return model.DynamicLoadSite{Line: line, Column: column}
	}
	// typeNames is nil for the TS `false`.
	resolveUsage := func(literal *ast.Node, typeNames *model.ImportedNames, runtimeLoad bool, specifier string) (string, bool) {
		target := analysis.ResolveImportTarget(resolve, specifier, sourceFile.FileName(), literal)
		if target.Resolved == "" && !target.External && typeNames != nil {
			usage.UncertainTypeImports = append(usage.UncertainTypeImports, model.UncertainTypeImport{Specifier: specifier, Names: *typeNames})
		}
		if target.Resolved == "" && !target.External && runtimeLoad && !jsonFileName.Test(specifier) {
			usage.UncertainRuntimeImports = append(usage.UncertainRuntimeImports, specifier)
		}
		return target.Resolved, target.IsMissing
	}
	// A bare specifier that did not resolve may name a workspace package whose dependencies are not
	// installed. specifier is nil for the default `withoutBundlerQuery(literal.text)`.
	addImport := func(literal *ast.Node, names model.ImportedNames, importsTypes bool, runtimeLoad bool, specifier *string) {
		resolvedSpecifier := withoutBundlerQuery(literal.Text())
		if specifier != nil {
			resolvedSpecifier = *specifier
		}
		var typeNames *model.ImportedNames
		if importsTypes {
			typeNames = &names
		}
		resolved, isMissing := resolveUsage(literal, typeNames, runtimeLoad, resolvedSpecifier)
		if resolved == file {
			return
		}
		if resolved != "" {
			usage.Imports = append(usage.Imports, model.ModuleImport{To: resolved, Names: names, ExplicitPlatform: namesPlatform(resolvedSpecifier, resolved)})
		} else if isMissing && !strings.HasPrefix(resolvedSpecifier, "/") {
			usage.Unresolved = append(usage.Unresolved, model.UnresolvedImport{Specifier: resolvedSpecifier, Names: names})
		}
	}

	recordExportAssignment := func(statement *ast.Node) {
		if statement.AsExportAssignment().IsExportEquals {
			usage.ExportEquals = true
		} else {
			usage.Exports = append(usage.Exports, exportedAt("default", statement))
		}
	}

	recordReexport := func(literal *ast.Node, clause *ast.Node) {
		names := allNames
		if clause != nil && ast.IsNamedExports(clause) {
			names = model.ImportedNames{Names: []string{}}
			for _, item := range clause.AsNamedExports().Elements.Nodes {
				names.Names = append(names.Names, item.PropertyNameOrName().Text())
			}
		}
		specifier := withoutBundlerQuery(literal.Text())
		to, isMissing := resolveUsage(literal, &names, false, specifier)
		if isMissing && !strings.HasPrefix(literal.Text(), "/") {
			usage.Unresolved = append(usage.Unresolved, model.UnresolvedImport{Specifier: specifier, Names: names})
		}
		if to == "" || to == file {
			return
		}
		reexport := model.ModuleReexport{To: to, ExplicitPlatform: namesPlatform(specifier, to)}
		if clause == nil {
			reexport.Star = true
		} else if ast.IsNamespaceExport(clause) {
			reexport.Namespace = clause.Name().Text()
		} else {
			pairs := []model.ReexportPair{}
			for _, item := range clause.AsNamedExports().Elements.Nodes {
				pairs = append(pairs, model.ReexportPair{Exported: item.Name().Text(), Local: item.PropertyNameOrName().Text()})
			}
			reexport.Pairs = pairs
		}
		usage.Reexports = append(usage.Reexports, reexport)
	}

	recordExportDeclaration := func(statement *ast.Node) {
		data := statement.AsExportDeclaration()
		clause := data.ExportClause
		if data.ModuleSpecifier != nil && ast.IsStringLiteralLike(data.ModuleSpecifier) {
			recordReexport(data.ModuleSpecifier, clause)
			return
		}
		if clause == nil || !ast.IsNamedExports(clause) {
			return
		}
		for _, item := range clause.AsNamedExports().Elements.Nodes {
			usage.Exports = append(usage.Exports, exportedAt(item.Name().Text(), item.Name()))
		}
	}

	recordImportDeclaration := func(statement *ast.Node, literal *ast.Node) {
		clause := statement.ImportClause()
		names := []string{}
		var bindings *ast.Node
		if clause != nil {
			bindings = clause.AsImportClause().NamedBindings
		}
		isNamespace := false
		if clause != nil && clause.AsImportClause().Name() != nil {
			names = append(names, "default")
		}
		if bindings != nil && ast.IsNamespaceImport(bindings) {
			isNamespace = true
		} else if bindings != nil {
			for _, item := range bindings.AsNamedImports().Elements.Nodes {
				names = append(names, item.PropertyNameOrName().Text())
			}
		}
		if isNamespace {
			addImport(literal, allNames, true, false, nil)
		} else {
			addImport(literal, model.ImportedNames{Names: names}, true, false, nil)
		}
	}

	generatedTypes := analysis.GeneratedGraphQLTypes(sourceFile)
	recordStatement := func(statement *ast.Node) {
		for _, name := range rootunused.CommonJsExportNames(statement) {
			if name.Text() != "__esModule" && name.Text() != "__proto__" {
				exported := exportedAt(name.Text(), name)
				exported.ExposedBy = []string{"default"}
				usage.Exports = append(usage.Exports, exported)
			}
		}
		if ast.IsExportAssignment(statement) {
			recordExportAssignment(statement)
			return
		}
		if ast.IsExportDeclaration(statement) {
			recordExportDeclaration(statement)
			return
		}
		if ast.IsImportDeclaration(statement) && ast.IsStringLiteralLike(statement.AsImportDeclaration().ModuleSpecifier) {
			recordImportDeclaration(statement, statement.AsImportDeclaration().ModuleSpecifier)
			return
		}
		if ast.IsImportEqualsDeclaration(statement) {
			reference := statement.AsImportEqualsDeclaration().ModuleReference
			if ast.IsExternalModuleReference(reference) && ast.IsStringLiteralLike(reference.Expression()) {
				addImport(reference.Expression(), allNames, true, false, nil)
				return
			}
		}
		for _, declared := range declaredExports(statement) {
			exported := exportedAt(declared.name, declared.node)
			exported.GeneratedType = generatedTypes[statement]
			exported.TypeOnly = ast.IsInterfaceDeclaration(statement) || ast.IsTypeAliasDeclaration(statement)
			usage.Exports = append(usage.Exports, exported)
		}
	}
	for _, statement := range statements {
		recordStatement(statement)
	}
	usage.ThenReadsModule = thenReadsModule(statements, usage.Exports)
	exposures := signatureExposure(statements)
	for index := range usage.Exports {
		exported := &usage.Exports[index]
		if owners, found := exposures.Get(exported.Name); found {
			exported.ExposedBy = owners.Values()
		}
	}
	declarationByLocal := jskit.NewMap[string, rootunused.LocalDeclaration]()
	for _, statement := range statements {
		for _, declared := range declaredExports(statement) {
			if ast.IsIdentifier(declared.node) {
				declarationByLocal.Set(declared.node.Text(), rootunused.LocalDeclaration{Name: declared.name, Statement: statement})
			}
		}
	}
	namedExports := rootunused.RecordLocalNamedExports(statements, declarationByLocal)
	usedInModule := jskit.NewSet[string]()
	// A reference outside the exporting statement, other than a property name, means the module
	// itself needs the binding.
	recordModuleUse := func(identifier *ast.Node) {
		declaration, known := declarationByLocal.Get(identifier.Text())
		if !known || (identifier.Pos() >= declaration.Statement.Pos() && identifier.End() <= declaration.Statement.End()) {
			return
		}
		parent := tsx.Parent(identifier)
		if nameOf(parent) == identifier && !ast.IsShorthandPropertyAssignment(parent) {
			return
		}
		if ast.IsExportSpecifier(parent) {
			return
		}
		usedInModule.Add(declaration.Name)
	}
	candidates := privateExportCandidates(sourceFile, file)
	reflectsModule := false

	// Declaration files reference modules from inside `declare module` blocks, by augmentation and by
	// triple-slash path.
	recordDeclarationReferences := func(node *ast.Node) {
		if ast.IsImportDeclaration(node) || ast.IsExportDeclaration(node) || ast.IsImportEqualsDeclaration(node) {
			// The statement loop above already recorded the top-level ones.
			if tsx.Parent(node) != sourceFile.AsNode() {
				recordStatement(node)
			}
		} else if ast.IsModuleDeclaration(node) && ast.IsStringLiteral(node.Name()) {
			addImport(node.Name(), allNames, true, false, nil)
		}
	}
	addReferencedFileImports(sourceFile, file, resolve, &usage)

	// A relative head limits the load to one project folder. Keep absolute heads as separate
	// evidence from unknown heads, which could load from anywhere in the project.
	besideFile := nodepath.Posix.Dirname(file)
	aliasPaths := architecture.TsconfigAliasPaths(resolver, sourceFile.FileName(), file)
	recordDynamicLoad := func(argument *ast.Node, call *ast.Node) {
		target := architecture.ResolvedPath(argument)
		if ast.IsStringLiteralLike(target) {
			addImport(target, allNames, false, true, nil)
			return
		}
		if architecture.StartsInTemporaryDirectory(target) {
			return
		}
		head := architecture.SpecifierHead(target)
		relative := strings.HasPrefix(head, ".")
		absolute := architecture.IsAbsoluteSpecifierHead(head)
		site := dynamicSiteAt(call)
		site.Paths = projectPathsOf(call, argument, file, &besideFile, aliasPaths)
		if head != "" && !relative && !absolute {
			if len(site.Paths) > 0 {
				usage.NamedLoads = append(usage.NamedLoads, site)
			}
			return
		}
		if relative {
			directory := nodepath.Posix.Dirname(nodepath.Posix.Join(nodepath.Posix.Dirname(file), head+"x"))
			site.Directory = &directory
		}
		site.Absolute = absolute
		usage.DynamicUnresolved = append(usage.DynamicUnresolved, site)
	}

	requireFactories := maintanalysis.RequireFactoryNames(sourceFile, architecture.IsLoaderShadowed)
	createdRequire := func(callee *ast.Node) *ast.Node {
		if requireFactories.Len() == 0 || !ast.IsIdentifier(callee) {
			return nil
		}
		initializer := architecture.ResolvedPath(callee)
		if ast.IsCallExpression(initializer) && maintanalysis.IsRequireFactory(initializer, requireFactories) {
			return initializer
		}
		return nil
	}
	urls := []*architecture.UrlModule{}
	recordWorker := func(node *ast.Node) {
		if url := architecture.ModuleUsageDynamicUrlModule(node); url != nil {
			urls = append(urls, url)
			return
		}
		// The worker runs the module without reading its exports.
		if nodeWorker := architecture.NodeWorkerModule(node); nodeWorker != nil {
			addImport(nodeWorker.Literal, model.ImportedNames{Names: []string{}}, false, false, &nodeWorker.Specifier)
		} else if sibling := siblingWorkerURL(node); sibling != nil {
			specifier := "./" + sibling.Text()
			addImport(sibling, model.ImportedNames{Names: []string{}}, false, false, &specifier)
		}
	}
	recordCallLoad := func(node *ast.Node) {
		if loaded := architecture.MetaUrlLoad(node); loaded != nil {
			addImport(loaded, allNames, false, true, nil)
			return
		}
		fileMatch := architecture.FileMatchLoad(node, file, aliasPaths)
		if fileMatch.FileMatch != nil || fileMatch.Unmatched != nil || fileMatch.Unresolvable {
			line, column := position(node)
			usage.DynamicUnresolved = append(usage.DynamicUnresolved, architecture.PatternCallSite(architecture.Position{Line: line, Column: column}, file, fileMatch))
			return
		}
		callee := tsx.Unreparse(node.Expression())
		resolving := ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "resolve"
		calleeTarget := callee
		if resolving {
			calleeTarget = tsx.Unreparse(callee.Expression())
		}
		factory := createdRequire(calleeTarget)
		var base *ast.Node
		if factory != nil && len(tsx.Arguments(factory)) > 0 {
			base = tsx.Arguments(factory)[0]
		}
		localFilename := base != nil && ast.IsIdentifier(base) && base.Text() == "__filename" && !architecture.IsLoaderShadowed(base)
		if factory != nil && (base == nil || (!maintanalysis.IsImportMetaUrl(base) && !localFilename)) {
			if arguments := tsx.Arguments(node); len(arguments) > 0 {
				site := dynamicSiteAt(node)
				site.Paths = projectPathsOf(node, arguments[0], file, nil, aliasPaths)
				usage.DynamicUnresolved = append(usage.DynamicUnresolved, site)
			}
			return
		}
		moduleRequire := ast.IsPropertyAccessExpression(callee) &&
			callee.Name().Text() == "require" &&
			ast.IsIdentifier(tsx.Unreparse(callee.Expression())) &&
			tsx.Unreparse(callee.Expression()).Text() == "module" &&
			!architecture.IsLoaderShadowed(tsx.Unreparse(callee.Expression()))
		loader := callee.Kind == ast.KindImportKeyword ||
			(ast.IsIdentifier(callee) && callee.Text() == "require" && !architecture.IsLoaderShadowed(callee)) ||
			moduleRequire ||
			factory != nil ||
			isSequelizeImport(sourceFile, callee)
		isRequireResolve := resolving &&
			ast.IsIdentifier(tsx.Unreparse(callee.Expression())) &&
			tsx.Unreparse(callee.Expression()).Text() == "require" &&
			!architecture.IsLoaderShadowed(tsx.Unreparse(callee.Expression()))
		arguments := tsx.Arguments(node)
		if len(arguments) > 0 && ast.IsStringLiteralLike(arguments[0]) && loadsActualModule(callee) {
			// Only what a test takes by name is used. A mock spreads the rest over its own exports.
			if names := destructuredImportNames(node); !names.All {
				addImport(arguments[0], names, false, true, nil)
			}
			return
		}
		if !loader && !isRequireResolve {
			if loadsThroughCallback(callee, arguments) {
				site := dynamicSiteAt(node)
				site.Paths = projectPathsOf(node, arguments[0], file, &besideFile, aliasPaths)
				usage.NamedLoads = append(usage.NamedLoads, site)
			}
			return
		}
		if len(arguments) == 0 {
			return
		}
		argument := arguments[0]
		if ast.IsStringLiteralLike(argument) {
			names := allNames
			if !resolving {
				names = destructuredImportNames(node)
			}
			addImport(argument, names, false, true, nil)
		} else {
			recordDynamicLoad(argument, node)
		}
	}
	trackPrivateExportUse := func(node *ast.Node) {
		if !reflectsModule && mayReflectModule(node) {
			reflectsModule = true
		}
		if ast.IsIdentifier(node) {
			inspectPrivateExportUse(candidates, node)
		}
	}
	recordTypeImport := func(node *ast.Node) {
		if ast.IsJSDocImportTag(node) && ast.IsStringLiteralLike(node.ModuleSpecifier()) {
			recordImportDeclaration(node, node.ModuleSpecifier())
			return
		}
		if !ast.IsImportTypeNode(node) ||
			!ast.IsLiteralTypeNode(node.AsImportTypeNode().Argument) ||
			!ast.IsStringLiteral(node.AsImportTypeNode().Argument.AsLiteralTypeNode().Literal) {
			return
		}
		// Only the root of import('./types').Shapes.Square is an export of the module.
		name := node.AsImportTypeNode().Qualifier
		for name != nil && ast.IsQualifiedName(name) {
			name = name.AsQualifiedName().Left
		}
		literal := node.AsImportTypeNode().Argument.AsLiteralTypeNode().Literal
		if name != nil {
			addImport(literal, model.ImportedNames{Names: []string{name.Text()}}, true, false, nil)
		} else {
			addImport(literal, allNames, true, false, nil)
		}
	}

	// JavaScript type imports live on attached doc comments, outside the ordinary child walk.
	checkDocs := sourceFile.AsNode().LoadFlags()&ast.NodeFlagsJavaScriptFile != 0 && reading.Mentions(maintanalysis.MarkImport)
	// Dynamic loads, workers, and import types can sit anywhere below the top level.
	// Doc comments hang on nodes of any kind, and only a name that is declared or tracked needs its references read.
	kinds := moduleUseKinds
	switch {
	case checkDocs:
		kinds = everyKind
	case declarationByLocal.Len() > 0 || candidates.Len() > 0 || len(namedExports.Lists) > 0:
		kinds = moduleUseAndNameKinds
	}
	reading.EachNode(kinds, func(node *ast.Node) {
		if checkDocs {
			for _, doc := range node.JSDoc(sourceFile) {
				maintanalysis.WalkNodes(doc, recordTypeImport)
			}
		}
		if ast.IsIdentifier(node) && declarationByLocal.Len() > 0 {
			recordModuleUse(node)
		}
		if candidates.Len() > 0 || len(namedExports.Lists) > 0 {
			trackPrivateExportUse(node)
		}
		if !sourceFile.IsDeclarationFile && ast.IsModuleDeclaration(node) && ast.IsStringLiteral(node.Name()) {
			addImport(node.Name(), allNames, true, false, nil)
		}
		if sourceFile.IsDeclarationFile {
			recordDeclarationReferences(node)
		}
		if (ast.IsStringLiteralLike(node) || node.Kind == ast.KindTemplateTail) && strings.Contains(node.Text(), "*") && scriptPattern.MatchString(node.Text()) && !isBundlerPattern(node) {
			line, _ := position(node)
			usage.FilePatterns = append(usage.FilePatterns, model.FilePattern{Line: line, Pattern: node.Text()})
		}
		if ast.IsNewExpression(node) {
			recordWorker(node)
		} else if ast.IsCallExpression(node) {
			recordCallLoad(node)
		} else if ast.IsImportTypeNode(node) {
			recordTypeImport(node)
		}
	})
	for index := range usage.Exports {
		exported := &usage.Exports[index]
		if usedInModule.Has(exported.Name) && !namedExports.Names.Has(exported.Name) {
			exported.UsedInModule = true
		}
	}
	recordPrivateExport := func(name string, candidate *privateExportCandidate) {
		if !candidate.locallyUsed || (reflectsModule && candidate.kind != "type") {
			return
		}
		text := sourceFile.Text()
		start := tsx.Start(sourceFile, candidate.statement)
		line := tsx.ECMALine(sourceFile, start)
		lineStarts := scanner.GetECMALineStarts(sourceFile)
		lineStart := int(lineStarts[line])
		if jskit.Trim(text[lineStart:start]) != "" {
			return
		}
		nextLine := len(text)
		if line+1 < len(lineStarts) {
			nextLine = int(lineStarts[line+1])
		}
		before := trailingLineBreak.Replace(text[lineStart:nextLine], func(*jsre.Match) string { return "" })
		if !exportLinePattern.Test(before) {
			return
		}
		for index := range usage.Exports {
			exported := &usage.Exports[index]
			if exported.Name != name {
				continue
			}
			exported.Runtime = candidate.kind != "type"
			if candidate.needsCompiler {
				exported.NeedsCompiler = true
			}
			exported.MakePrivate = &model.FixChange{
				File:   file,
				Line:   line + 1,
				Before: before,
				After: exportPrefixPattern.Replace(before, func(match *jsre.Match) string {
					return match.Groups[1]
				}),
			}
			return
		}
	}
	candidates.Each(recordPrivateExport)
	recordForwardedTypeReexports := func() {
		if sourceFile.IsDeclarationFile {
			return
		}
		for _, statement := range statements {
			if !ast.IsExportDeclaration(statement) {
				continue
			}
			removal, removable := typeReexportRemoval(sourceFile, statement)
			if !removable {
				continue
			}
			for index := range usage.Exports {
				exported := &usage.Exports[index]
				if exported.Name != removal.name {
					continue
				}
				exported.MakePrivate = &model.FixChange{File: file, Line: removal.line, Before: removal.before, After: removal.after}
				exported.ForwardsImportedType = true
				break
			}
		}
	}
	recordWorkerUrlImports := func() {
		for _, url := range urls {
			if architecture.IsLoaderShadowed(url.UrlConstructor) {
				continue
			}
			// A worker runs the module without reading its exports.
			for _, literal := range url.Literals {
				addImport(literal, model.ImportedNames{Names: []string{}}, false, false, nil)
			}
		}
	}
	recordForwardedTypeReexports()
	if !sourceFile.IsDeclarationFile && !reflectsModule {
		rootunused.RecordLocalNamedExportFixes(sourceFile, file, namedExports, usedInModule, usage.Exports)
	}
	if len(urls) > 0 {
		recordWorkerUrlImports()
	}
	usage.OnlyTypes = exportsOnlyTypes(statements, usage.Exports)
	usage.Unresolved = architecture.WithAliasTargets(usage.Unresolved, aliasPaths)
	return usage
}

// Sequelize's `sequelize.import(path)` loads the model file at the path, as the index that sequelize-cli 4 writes does.
// Other objects in such a file have `import` methods that load no module, so the receiver must be named for it.
func isSequelizeImport(source *ast.SourceFile, callee *ast.Node) bool {
	var name string
	switch {
	case ast.IsPropertyAccessExpression(callee):
		name = callee.Name().Text()
	case ast.IsElementAccessExpression(callee):
		argument := callee.AsElementAccessExpression().ArgumentExpression
		if ast.IsStringLiteralLike(argument) {
			name = argument.Text()
		}
	}
	return name == "import" && receiverNamedSequelize(callee) && importsSequelize(source)
}

func importsSequelize(source *ast.SourceFile) bool {
	const module = "sequelize"
	if nodeImport(source, module, "", true) != nil || nodeImport(source, module, "Sequelize", false) != nil ||
		nodeImport(source, module, "default", false) != nil {
		return true
	}
	return maintanalysis.SearchNodes(source.AsNode(), func(node *ast.Node) model.WalkStep {
		if requiresModule(node, module) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

func receiverNamedSequelize(callee *ast.Node) bool {
	receiver := tsx.Unreparse(callee.Expression())
	if ast.IsPropertyAccessExpression(receiver) {
		receiver = receiver.Name()
	}
	return ast.IsIdentifier(receiver) && strings.EqualFold(receiver.Text(), "sequelize")
}

// loadsThroughCallback is app.loader.require(name, View => …): a loader of its own, called as AMD does, with a name that
// the text does not hold.
func loadsThroughCallback(callee *ast.Node, arguments []*ast.Node) bool {
	return ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "require" && len(arguments) > 1 &&
		!ast.IsStringLiteralLike(arguments[0]) && ast.IsFunctionExpressionOrArrowFunction(arguments[1])
}

// exportsOnlyTypes is whether a file exports types and nothing in it runs. What it exports from another module can be of
// code.
func exportsOnlyTypes(statements []*ast.Node, exports []model.ExportedName) bool {
	if len(exports) == 0 || slices.ContainsFunc(exports, func(exported model.ExportedName) bool { return !exported.TypeOnly }) {
		return false
	}
	return !slices.ContainsFunc(statements, func(statement *ast.Node) bool {
		switch statement.Kind {
		case ast.KindImportDeclaration, ast.KindInterfaceDeclaration, ast.KindTypeAliasDeclaration:
			return false
		case ast.KindExportDeclaration:
			exported := statement.AsExportDeclaration()
			return exported.ModuleSpecifier != nil && !exported.IsTypeOnly
		}
		return !tsx.HasModifier(statement, ast.KindDeclareKeyword)
	})
}

// nameOf is `'name' in node ? node.name : undefined` for the node kinds that carry a name member.
func nameOf(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return node.Name()
}
