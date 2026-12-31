package maint

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/binder"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Move a substantial record rather than creating one companion per small type.
const (
	minimumRecordLines = 20
	maximumRecordLines = 80
)

var (
	measuredLines        = regexp.MustCompile(`has ([0-9]+) lines of code \(limit ([0-9]+)`)
	movableFileName      = regexp.MustCompile(`^[\w.-]+\.ts$`)
	relativeSpecifier    = regexp.MustCompile(`^\.\.?/`)
	scriptSpecifier      = regexp.MustCompile(`\.[cm]?js$`)
	commentInDeclaration = regexp.MustCompile(`//|/\*`)
)

func scalarType(kind ast.Kind) bool {
	switch kind {
	case ast.KindStringKeyword, ast.KindBooleanKeyword, ast.KindNumberKeyword, ast.KindUndefinedKeyword,
		ast.KindUnknownKeyword:
		return true
	}
	return false
}

func hasLocal(source *ast.SourceFile, name string) bool {
	_, ok := source.AsNode().Locals()[name]
	return ok
}

func selfContainedType(typeNode *ast.Node, source *ast.SourceFile) bool {
	switch {
	case scalarType(typeNode.Kind):
		return true
	case ast.IsTypeLiteralNode(typeNode):
		return recordFields(typeNode.AsTypeLiteralNode().Members.Nodes, source)
	case ast.IsArrayTypeNode(typeNode):
		return selfContainedType(typeNode.AsArrayTypeNode().ElementType, source)
	case ast.IsUnionTypeNode(typeNode):
		for _, member := range typeNode.AsUnionTypeNode().Types.Nodes {
			if !selfContainedType(member, source) {
				return false
			}
		}
		return true
	case ast.IsLiteralTypeNode(typeNode):
		literal := typeNode.AsLiteralTypeNode().Literal
		return literal.Kind == ast.KindNullKeyword || ast.IsStringLiteral(literal)
	}
	if !ast.IsTypeReferenceNode(typeNode) {
		return false
	}
	reference := typeNode.AsTypeReferenceNode()
	if !ast.IsIdentifier(reference.TypeName) || hasLocal(source, reference.TypeName.Text()) {
		return false
	}
	var arguments []*ast.Node
	if reference.TypeArguments != nil {
		arguments = reference.TypeArguments.Nodes
	}
	switch reference.TypeName.Text() {
	case "Date":
		return reference.TypeArguments == nil
	case "Array", "ReadonlyArray":
		return len(arguments) == 1 && selfContainedType(arguments[0], source)
	}
	return false
}

func recordFields(members []*ast.Node, source *ast.SourceFile) bool {
	for _, member := range members {
		if !ast.IsPropertySignatureDeclaration(member) || !ast.IsIdentifier(member.Name()) {
			return false
		}
		if typeNode := member.Type(); typeNode == nil || !selfContainedType(typeNode, source) {
			return false
		}
	}
	return true
}

// reExported: a name listed in `export { Name }` or `export default Name` would become a re-export of an import,
// which isolated modules reject for a type unless it is written `export type`.
func reExported(source *ast.SourceFile, name string) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(statement) {
			expression := statement.AsExportAssignment().Expression
			if ast.IsIdentifier(expression) && expression.Text() == name {
				return true
			}
			continue
		}
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		declaration := statement.AsExportDeclaration()
		if declaration.ModuleSpecifier != nil || declaration.ExportClause == nil || !ast.IsNamedExports(declaration.ExportClause) {
			continue
		}
		for _, element := range declaration.ExportClause.AsNamedExports().Elements.Nodes {
			exported := element.AsExportSpecifier().PropertyName
			if exported == nil {
				exported = element.Name()
			}
			if exported.Text() == name {
				return true
			}
		}
	}
	return false
}

// resolvesFinding: the record leaves only when that brings the module back within the rule's limit. A module far
// over it keeps its finding, so moving one record there adds a file without resolving anything.
func resolvesFinding(message string, recordLines int) bool {
	measured := measuredLines.FindStringSubmatch(message)
	if measured == nil {
		return true
	}
	lines, _ := strconv.ParseFloat(measured[1], 64)
	limit, _ := strconv.ParseFloat(measured[2], 64)
	// The import that replaces the record adds one line.
	return lines-float64(recordLines)+1 <= limit
}

func relativeImportSpecifiers(source *ast.SourceFile) []string {
	var specifiers []string
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		specifier := statement.AsImportDeclaration().ModuleSpecifier
		if ast.IsStringLiteral(specifier) && relativeSpecifier.MatchString(specifier.Text()) {
			specifiers = append(specifiers, specifier.Text())
		}
	}
	return specifiers
}

// extensionRequired: Node16 and NodeNext resolution, and Node's own ES module loader, require the extension on
// relative imports.
func (r *run) extensionRequired(entry *sitefix.File) bool {
	options := r.projectOptions(entry)
	if options.ModuleResolution == core.ModuleResolutionKindNode16 || options.ModuleResolution == core.ModuleResolutionKindNodeNext ||
		options.Module == core.ModuleKindNode16 || options.Module == core.ModuleKindNodeNext {
		return true
	}
	return r.moduleManifest(entry)
}

// moduleManifest is whether ts.findConfigFile finds a package.json above the file, inside the project, whose
// readConfigFile config has `type: 'module'`.
func (r *run) moduleManifest(entry *sitefix.File) bool {
	paths := r.paths()
	root := r.options.Project.Root()
	for folder := paths.Dirname(entry.Absolute); ; {
		relative := paths.Relative(root, root, folder)
		if relative == ".." || strings.HasPrefix(relative, ".."+paths.Sep()) || paths.IsAbsolute(relative) {
			return false
		}
		manifest := paths.Join(relative, "package.json")
		if text, ok := r.options.Project.ReadFile(manifest); ok {
			fileName := tspath.NormalizePath(paths.Join(folder, "package.json"))
			config, _ := tsoptions.ParseConfigFileTextToJson(fileName, tspath.Path(fileName), strings.TrimPrefix(text, "\uFEFF"))
			object, isObject := config.(interface{ Get(string) (any, bool) })
			if !isObject {
				return false
			}
			moduleType, _ := object.Get("type")
			return moduleType == "module"
		}
		if relative == "" {
			return false
		}
		folder = paths.Dirname(folder)
	}
}

// companionSpecifier is the companion's specifier written the way the module's other relative imports are written.
func (r *run) companionSpecifier(stem string, entry *sitefix.File) string {
	relative := relativeImportSpecifiers(entry.Source)
	withExtension := false
	if len(relative) > 0 {
		for _, specifier := range relative {
			if scriptSpecifier.MatchString(specifier) {
				withExtension = true
				break
			}
		}
	} else {
		withExtension = r.extensionRequired(entry)
	}
	if withExtension {
		return "./" + stem + ".js"
	}
	return "./" + stem
}

// trailingLineBreaks is /(\r?\n)(\r?\n)?$/.exec(text) ?? ["", ""]: the last line break before the end and, when two
// end the text, the one before it as lineBreak.
func trailingLineBreaks(text string) (lineBreak string, blankLine string) {
	last := trailingLineBreak(text)
	if last == "" {
		return "", ""
	}
	if previous := trailingLineBreak(text[:len(text)-len(last)]); previous != "" {
		return previous, last
	}
	return last, ""
}

func trailingLineBreak(text string) string {
	switch {
	case strings.HasSuffix(text, "\r\n"):
		return "\r\n"
	case strings.HasSuffix(text, "\n"):
		return "\n"
	}
	return ""
}

// leadingLineBreak is the length of /^\r?\n/ in text, 0 for none.
func leadingLineBreak(text string) int {
	switch {
	case strings.HasPrefix(text, "\n"):
		return 1
	case strings.HasPrefix(text, "\r\n"):
		return 2
	}
	return 0
}

// blankBelow is /^(?:\r?\n\r?\n|\s*$)/.
func blankBelow(text string) bool {
	if first := leadingLineBreak(text); first > 0 && leadingLineBreak(text[first:]) > 0 {
		return true
	}
	return blank(text)
}

// removalEdit deletes the record from the end of the line above, so the edit stays within lines. The blank line above
// goes too when a blank line or the end of the file follows, which leaves one separator, not two.
func removalEdit(statement *ast.Node, text string) sitefix.Edit {
	statementStart := start(statement)
	lineBreak, blankLine := trailingLineBreaks(text[:statementStart])
	removed := len(lineBreak)
	if blankBelow(text[statement.End():]) {
		removed += len(blankLine)
	}
	return sitefix.Edit{Start: statementStart - removed, End: statement.End()}
}

func importEdits(statement *ast.Node, source *ast.SourceFile, text string, importText string) []sitefix.Edit {
	var lastImport *ast.Node
	for _, candidate := range tsx.Statements(source.AsNode()) {
		if ast.IsImportDeclaration(candidate) {
			lastImport = candidate
		}
	}
	statementStart := start(statement)
	if lastImport == nil || lastImport.Pos() > statement.Pos() {
		return []sitefix.Edit{{Start: statementStart, End: statement.End(), NewText: importText}}
	}
	gap := text[lastImport.End():statementStart]
	// A record right below the imports becomes their last line in one edit, which reads as one short hunk.
	if blank(gap) {
		return []sitefix.Edit{{Start: lastImport.End() + strings.IndexByte(gap, '\n') + 1, End: statement.End(), NewText: importText}}
	}
	// Inserted ahead of the last import, the fix's explanatory comment lands on the new import, not on later code.
	insertion := start(lastImport)
	return []sitefix.Edit{{Start: insertion, End: insertion, NewText: importText + newlineOf(text)}, removalEdit(statement, text)}
}

// movableRecord is a plain, single-declaration record that stands alone on its lines and is the size the finding asks
// to move; ok is false for any other statement.
func movableRecord(statement *ast.Node, source *ast.SourceFile, text string, message string) (name string, before string, count int, ok bool) {
	isInterface := ast.IsInterfaceDeclaration(statement)
	if !isInterface && !ast.IsTypeAliasDeclaration(statement) {
		return "", "", 0, false
	}
	if len(modifierNodes(statement)) > 0 || statement.TypeParameterList() != nil ||
		(isInterface && statement.AsInterfaceDeclaration().HeritageClauses != nil) {
		return "", "", 0, false
	}
	name = statement.Name().Text()
	if reExported(source, name) {
		return "", "", 0, false
	}
	if symbol := source.AsNode().Locals()[name]; symbol == nil || len(symbol.Declarations) != 1 {
		return "", "", 0, false
	}
	var members []*ast.Node
	if isInterface {
		members = statement.AsInterfaceDeclaration().Members.Nodes
	} else if aliased := statement.AsTypeAliasDeclaration().Type; ast.IsTypeLiteralNode(aliased) {
		members = aliased.AsTypeLiteralNode().Members.Nodes
	} else {
		return "", "", 0, false
	}
	if !recordFields(members, source) {
		return "", "", 0, false
	}
	statementStart := start(statement)
	before = text[statementStart:statement.End()]
	count = lineCount(before)
	if count < minimumRecordLines || count > maximumRecordLines {
		return "", "", 0, false
	}
	codeLines := 0
	for line := range strings.SplitSeq(before, "\n") {
		if !blank(line) {
			codeLines++
		}
	}
	if !resolvesFinding(message, codeLines) {
		return "", "", 0, false
	}
	after := text[statement.End():]
	if lineStart(text, statementStart) != statementStart || (after != "" && leadingLineBreak(after) == 0) {
		return "", "", 0, false
	}
	// Comments with directives or documentation links can refer to the original module.
	if commentInDeclaration.MatchString(text[statement.Pos():statement.End()]) {
		return "", "", 0, false
	}
	return name, before, count, true
}

// largeModule moves one private record type into a sibling `<module>.types.ts`. It needs Options.Project, which lists
// the module's folder.
func (r *run) largeModule(input sitefix.Input) *sitefix.Result {
	entry := input.File
	file, ok := input.Finding.Get("file").(string)
	if r.options.Project == nil || entry == nil || entry.Source == nil || !ok {
		return nil
	}
	source := entry.Source
	paths := r.paths()
	baseName := paths.Basename(file)
	if !ast.IsExternalModule(source) || source.IsDeclarationFile || !movableFileName.MatchString(baseName) {
		return nil
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if ast.IsModuleDeclaration(statement) {
			return nil
		}
	}
	stem := strings.TrimSuffix(baseName, ".ts") + ".types"
	folder := paths.Relative(r.options.Project.Root(), r.options.Project.Root(), paths.Dirname(entry.Absolute))
	siblings, ok := r.options.Project.ReadDir(folder)
	if !ok {
		return nil
	}
	lowerStem := jskit.ToLowerCase(stem)
	for _, sibling := range siblings {
		if lower := jskit.ToLowerCase(sibling); lower == lowerStem || strings.HasPrefix(lower, lowerStem+".") {
			return nil
		}
	}
	binder.BindSourceFile(source)
	message, _ := input.Finding.Get("message").(string)
	for _, statement := range tsx.Statements(source.AsNode()) {
		name, before, count, movable := movableRecord(statement, source, entry.Text, message)
		if !movable {
			continue
		}
		created := nodepath.Posix.Join(nodepath.Posix.Dirname(strings.ReplaceAll(file, "\\", "/")), stem+".ts")
		importText := "import type { " + name + " } from '" + r.companionSpecifier(stem, entry) + "';"
		return &sitefix.Result{
			Edits:         importEdits(statement, source, entry.Text, importText),
			CreatedModule: &sitefix.CreatedModule{File: created, Text: "export " + before + newlineOf(entry.Text)},
			Note: "Moves the " + strconv.Itoa(count) + "-line private record into a sibling type module. Verify your " +
				"build includes the companion file when publishing declarations.",
			RequiresReview: true,
		}
	}
	return nil
}
