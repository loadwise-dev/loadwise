package rootunused

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// NamedExports is the interface NamedExports: Lists are the local `export { a, b }` declarations.
type NamedExports struct {
	Lists []*ast.Node
	Names *jskit.Set[string]
}

// LocalDeclaration is the value type of recordLocalNamedExports's declarationByLocal map.
type LocalDeclaration struct {
	Name      string
	Statement *ast.Node
}

func isModuleExports(node *ast.Node) bool {
	return ast.IsModuleExportsAccessExpression(node) && !architecture.IsLoaderShadowed(node.Expression())
}

// CommonJsExportNames is commonJsExportNames: identifiers or string literals.
// Keep dynamic exports opaque. A default import of a CommonJS module receives the whole object.
func CommonJsExportNames(statement *ast.Node) []*ast.Node {
	if !ast.IsExpressionStatement(statement) {
		return []*ast.Node{}
	}
	expression := tsx.Unreparse(statement.Expression())
	if !ast.IsBinaryExpression(expression) {
		return []*ast.Node{}
	}
	binary := expression.AsBinaryExpression()
	left, right, operatorToken := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right), binary.OperatorToken
	if operatorToken.Kind != ast.KindEqualsToken || !ast.IsAccessExpression(left) {
		return []*ast.Node{}
	}
	if isModuleExports(left) && ast.IsObjectLiteralExpression(right) {
		names := []*ast.Node{}
		for _, property := range right.Properties() {
			name := property.Name()
			if name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) {
				names = append(names, name)
			}
		}
		return names
	}
	receiver := tsx.Unreparse(left.Expression())
	namedExports := ast.IsIdentifier(receiver) && receiver.Text() == "exports" && !architecture.IsLoaderShadowed(receiver)
	if namedExports || isModuleExports(receiver) {
		if name := ast.GetElementOrPropertyAccessName(left); name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) {
			return []*ast.Node{name}
		}
	}
	return []*ast.Node{}
}

// LocalCommonJSHelpers finds helpers called by another function in a module.exports shorthand list.
// A call to a shadowing parameter or a recursive call does not keep the helper alive.
func LocalCommonJSHelpers(statements []*ast.Node) map[string]bool {
	exported := map[string]bool{}
	for _, statement := range statements {
		for _, name := range CommonJsExportNames(statement) {
			if ast.IsShorthandPropertyAssignment(tsx.Parent(name)) {
				exported[name.Text()] = true
			}
		}
	}
	if len(exported) == 0 {
		return nil
	}
	facts := &fileFacts{hoistedVarsByBody: map[*ast.Node]map[string]bool{}}
	helpers := map[string]bool{}
	for _, statement := range statements {
		if !ast.IsFunctionDeclaration(statement) || statement.Name() == nil || statement.Body() == nil || !exported[statement.Name().Text()] {
			continue
		}
		caller := statement.Name().Text()
		maintanalysis.WalkNodes(statement.Body(), func(node *ast.Node) {
			if !ast.IsCallExpression(node) {
				return
			}
			target := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
			if ast.IsIdentifier(target) && target.Text() != caller && exported[target.Text()] && !shadowedLocally(facts, target) {
				helpers[target.Text()] = true
			}
		})
	}
	return helpers
}

func isLocalNamedExportList(statement *ast.Node) bool {
	if !ast.IsExportDeclaration(statement) {
		return false
	}
	declaration := statement.AsExportDeclaration()
	if declaration.ModuleSpecifier != nil || declaration.IsTypeOnly {
		return false
	}
	clause := declaration.ExportClause
	return clause != nil && ast.IsNamedExports(clause) && len(clause.AsNamedExports().Elements.Nodes) >= 2
}

// namedExportElements is `list.exportClause.elements` of a node isLocalNamedExportList accepted.
func namedExportElements(list *ast.Node) []*ast.Node {
	return list.AsExportDeclaration().ExportClause.AsNamedExports().Elements.Nodes
}

// Exporting an imported value can keep that import alive in TypeScript's output.
func localRuntimeBindingNames(statement *ast.Node) []string {
	if tsx.HasModifier(statement, ast.KindDeclareKeyword) {
		return []string{}
	}
	if ast.IsVariableStatement(statement) {
		names := []string{}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			for _, binding := range architecture.BindingNames(declaration.Name()) {
				names = append(names, binding.Text())
			}
		}
		return names
	}
	if !ast.IsClassDeclaration(statement) && !(ast.IsFunctionDeclaration(statement) && statement.Body() != nil) {
		return []string{}
	}
	if name := statement.Name(); name != nil {
		return []string{name.Text()}
	}
	return []string{}
}

func canRemoveEntry(specifier *ast.Node) bool {
	data := specifier.AsExportSpecifier()
	return data.PropertyName == nil && !data.IsTypeOnly && ast.IsIdentifier(specifier.Name())
}

// RecordLocalNamedExports is recordLocalNamedExports.
func RecordLocalNamedExports(statements []*ast.Node, declarationByLocal *jskit.Map[string, LocalDeclaration]) NamedExports {
	lists := []*ast.Node{}
	for _, statement := range statements {
		if isLocalNamedExportList(statement) {
			lists = append(lists, statement)
		}
	}
	names := jskit.NewSet[string]()
	if len(lists) == 0 {
		return NamedExports{Lists: lists, Names: names}
	}
	runtimeBindings := jskit.NewSet[string]()
	for _, statement := range statements {
		for _, name := range localRuntimeBindingNames(statement) {
			runtimeBindings.Add(name)
		}
	}
	for _, statement := range lists {
		for _, entry := range namedExportElements(statement) {
			text := entry.Name().Text()
			if !canRemoveEntry(entry) || !runtimeBindings.Has(text) || declarationByLocal.Has(text) {
				continue
			}
			declarationByLocal.Set(text, LocalDeclaration{Name: text, Statement: statement})
			names.Add(text)
		}
	}
	return NamedExports{Lists: lists, Names: names}
}

// listEdit is Pick<FixChange, 'line' | 'before' | 'after'>.
type listEdit struct {
	line   int
	before string
	after  string
}

// isCommaSeparator is /^\s*,\s*$/.test(text): the JavaScript \s set is exactly what trim removes.
func isCommaSeparator(text string) bool {
	return jskit.Trim(text) == ","
}

// withoutLineBreak is text.replace(/\r?\n$|\r$/, ”).
func withoutLineBreak(text string) string {
	switch {
	case strings.HasSuffix(text, "\r\n"):
		return text[:len(text)-2]
	case strings.HasSuffix(text, "\n"), strings.HasSuffix(text, "\r"):
		return text[:len(text)-1]
	}
	return text
}

// lineStartAt is sourceFile.getLineStarts()[line] (the compiler's line map breaks at \r, U+2028 and U+2029 as well).
func lineStartAt(lineStarts []int, line int, text string) int {
	if line < len(lineStarts) {
		return lineStarts[line]
	}
	return len(text)
}

func ecmaLineStarts(sourceFile *ast.SourceFile) []int {
	positions := scanner.GetECMALineStarts(sourceFile)
	starts := make([]int, len(positions))
	for index, position := range positions {
		starts[index] = int(position)
	}
	return starts
}

// removeEntry works in byte offsets of the file text; the strings it returns are the same as the TS slices.
func removeEntry(sourceFile *ast.SourceFile, elements []*ast.Node, index int) (listEdit, bool) {
	text := sourceFile.Text()
	entry := elements[index]
	var next *ast.Node
	if index+1 < len(elements) {
		next = elements[index+1]
	}
	var start, end int
	var separator string
	if next != nil {
		start = tsx.Start(sourceFile, entry)
		end = tsx.Start(sourceFile, next)
		separator = text[entry.End():end]
	} else {
		start = elements[index-1].End()
		end = entry.End()
		separator = text[start:tsx.Start(sourceFile, entry)]
	}
	if !isCommaSeparator(separator) {
		return listEdit{}, false
	}
	line := tsx.ECMALine(sourceFile, start)
	if tsx.ECMALine(sourceFile, end) != line {
		return listEdit{}, false
	}
	lineStarts := ecmaLineStarts(sourceFile)
	lineStart := lineStarts[line]
	nextLine := lineStartAt(lineStarts, line+1, text)
	before := withoutLineBreak(text[lineStart:nextLine])
	return listEdit{
		line:   line + 1,
		before: before,
		after:  before[:start-lineStart] + before[end-lineStart:],
	}, true
}

// exportNamed points at the first export with that name, so that it can be changed in place.
func exportNamed(exports []model.ExportedName, name string) *model.ExportedName {
	for position := range exports {
		if exports[position].Name == name {
			return &exports[position]
		}
	}
	return nil
}

// RecordLocalNamedExportFixes is recordLocalNamedExportFixes; it mutates the entries of exports in place.
func RecordLocalNamedExportFixes(sourceFile *ast.SourceFile, file string, namedExports NamedExports, usedInModule *jskit.Set[string], exports []model.ExportedName) {
	// Removing names leaves the export declaration in place as a module marker.
	for _, list := range namedExports.Lists {
		elements := namedExportElements(list)
		for index, entry := range elements {
			entryName := entry.Name().Text()
			if !canRemoveEntry(entry) || !namedExports.Names.Has(entryName) || !usedInModule.Has(entryName) {
				continue
			}
			edit, removable := removeEntry(sourceFile, elements, index)
			exported := exportNamed(exports, entryName)
			if !removable || exported == nil {
				continue
			}
			exported.Runtime = true
			exported.MakePrivate = &model.FixChange{File: file, Line: edit.line, Before: edit.before, After: edit.after}
			if namedList, listed := listEntry(sourceFile, elements, index, edit.line); listed {
				exported.NamedList = &namedList
			}
		}
	}
}

// listEntryRemovedBy finds the local export list entry whose removal makes change.
func listEntryRemovedBy(sourceFile *ast.SourceFile, change model.FixChange) (model.NamedExportListEntry, bool) {
	for _, statement := range sourceFile.Statements.Nodes {
		if !ast.IsExportDeclaration(statement) || statement.ModuleSpecifier() != nil {
			continue
		}
		clause := statement.AsExportDeclaration().ExportClause
		if clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		elements := clause.Elements()
		for index := range elements {
			edit, removable := removeEntry(sourceFile, elements, index)
			if removable && edit.line == change.Line && edit.before == change.Before && edit.after == change.After {
				return listEntry(sourceFile, elements, index, edit.line)
			}
		}
	}
	return model.NamedExportListEntry{}, false
}

// listEntry gives the offsets of every entry within the line, when the whole list sits on the line of the edit. The
// offsets are UTF-16 units, as the TS slices them.
func listEntry(sourceFile *ast.SourceFile, elements []*ast.Node, index int, line int) (model.NamedExportListEntry, bool) {
	row := line - 1
	rowOf := func(position int) int { return tsx.ECMALine(sourceFile, position) }
	if rowOf(tsx.Start(sourceFile, elements[0])) != row || rowOf(elements[len(elements)-1].End()) != row {
		return model.NamedExportListEntry{}, false
	}
	text := sourceFile.Text()
	lineStart := ecmaLineStarts(sourceFile)[row]
	lineStartUnits := tsx.UTF16Offset(text, lineStart)
	spans := make([][2]int, len(elements))
	for position, element := range elements {
		spans[position] = [2]int{
			tsx.UTF16Offset(text, tsx.Start(sourceFile, element)) - lineStartUnits,
			tsx.UTF16Offset(text, element.End()) - lineStartUnits,
		}
	}
	return model.NamedExportListEntry{Spans: spans, Index: index}, true
}

// WithoutListEntries is withoutListEntries: ok is false where the TS returns undefined.
// The line with every chosen entry removed, or undefined when a separator is not a plain comma.
// A run of removed entries takes the comma after it, or the comma before it at the end of the list.
func WithoutListEntries(text string, spans [][2]int, removed *jskit.Set[int]) (string, bool) {
	for index := 0; index+1 < len(spans); index++ {
		if !isCommaSeparator(jskit.Slice(text, spans[index][1], spans[index+1][0])) {
			return "", false
		}
	}
	if removed.Len() == len(spans) {
		suffix := jskit.SliceFrom(text, spans[len(spans)-1][1])
		listScanner := scanner.NewScanner()
		listScanner.SetText(suffix)
		token := listScanner.Scan()
		trailingComma := token == ast.KindCommaToken
		// Keep comments around the list while removing any trailing comma with its entries.
		closing := suffix
		if trailingComma {
			closing = suffix[:listScanner.TokenStart()] + suffix[listScanner.TokenEnd():]
		}
		// An empty list requires the trailing comma and closing brace to be in the editable line.
		if trailingComma {
			token = listScanner.Scan()
		}
		if token != ast.KindCloseBraceToken {
			return "", false
		}
		return jskit.Slice(text, 0, spans[0][0]) + closing, true
	}
	after := text
	remaining := len(spans)
	for remaining > 0 {
		remaining--
		last := remaining
		if !removed.Has(last) {
			continue
		}
		first := last
		for removed.Has(first - 1) {
			first--
		}
		var start, end int
		if last+1 < len(spans) {
			start, end = spans[first][0], spans[last+1][0]
		} else {
			start, end = spans[first-1][1], spans[last][1]
		}
		after = jskit.Slice(after, 0, start) + jskit.SliceFrom(after, end)
		remaining = first
	}
	return after, true
}
