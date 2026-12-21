package syncio

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	nodePrefixRe     = jsre.MustCompile(`^node:`, "")
	leadingIndentRe  = jsre.MustCompile(`^[ \t]*`, "")
	importPreambleRe = jsre.MustCompile(`^(?:\x{FEFF})?(?:#![^\r\n]*(?:\r\n|\n|\r))?`, "")
)

type moduleNames struct {
	moduleName string
	names      []string
}

func (m *moduleNames) add(name string) {
	if !slices.Contains(m.names, name) {
		m.names = append(m.names, name)
	}
}

type orderedModuleImports struct {
	entries []*moduleNames
}

func (o *orderedModuleImports) add(moduleName, name string) {
	for _, entry := range o.entries {
		if entry.moduleName == moduleName {
			entry.add(name)
			return
		}
	}
	o.entries = append(o.entries, &moduleNames{moduleName: moduleName, names: []string{name}})
}

type bindingDeclaration struct {
	statement *ast.Node
	element   *ast.Node
	elements  []*ast.Node
	specifier *ast.Node
}

type requiredBinding struct {
	element     *ast.Node
	pattern     *ast.Node
	initializer *ast.Node
}

func moduleNameOf(specifier *ast.Node) string {
	if specifier == nil || !ast.IsStringLiteralLike(specifier) {
		return ""
	}
	return nodePrefixRe.Replace(specifier.Text(), func(*jsre.Match) string { return "" })
}

func requiredModuleName(initializer *ast.Node) string {
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return ""
	}
	expr := initializer.Expression()
	args := initializer.Arguments()
	if !ast.IsIdentifier(expr) || expr.Text() != "require" || len(args) != 1 {
		return ""
	}
	return moduleNameOf(args[0])
}

func moduleSpecifierOf(statement *ast.Node) *ast.Node {
	if ast.IsImportDeclaration(statement) {
		return statement.AsImportDeclaration().ModuleSpecifier
	}
	if ast.IsImportEqualsDeclaration(statement) {
		ref := statement.AsImportEqualsDeclaration().ModuleReference
		if ref != nil && ast.IsExternalModuleReference(ref) {
			return ref.AsExternalModuleReference().Expression
		}
		return nil
	}
	for _, decl := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		init := decl.Initializer()
		if init != nil && ast.IsCallExpression(init) && requiredModuleName(init) != "" {
			return init.Arguments()[0]
		}
	}
	return nil
}

func semicolonOf(text string, statement *ast.Node, sourceFile *ast.SourceFile) string {
	start := fixkit.Start(sourceFile, statement)
	if strings.HasSuffix(jskit.TrimEnd(text[start:statement.End()]), ";") {
		return ";"
	}
	return ""
}

func linesAfter(text string, statement *ast.Node, sourceFile *ast.SourceFile, lines []string) sitefix.Edit {
	lineBreak := "\n"
	if strings.Contains(text, "\r\n") {
		lineBreak = "\r\n"
	}
	statementStart := fixkit.Start(sourceFile, statement)
	lineStart := 0
	if statementStart > 0 {
		lineStart = strings.LastIndexByte(text[:statementStart], '\n') + 1
	}
	indentation := ""
	if m := leadingIndentRe.Exec(text[lineStart:]); m != nil {
		indentation = m.Groups[0]
	}
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(lineBreak)
		b.WriteString(indentation)
		b.WriteString(line)
	}
	return sitefix.Edit{Start: statement.End(), End: statement.End(), NewText: b.String()}
}

func importLinesEdit(sourceFile *ast.SourceFile, anchor *ast.Node, namesByModule *orderedModuleImports) (sitefix.Edit, bool) {
	text := sourceFile.Text()
	specifier := moduleSpecifierOf(anchor)
	if specifier == nil || !ast.IsStringLiteralLike(specifier) {
		return sitefix.Edit{}, false
	}
	quote := text[fixkit.Start(sourceFile, specifier) : fixkit.Start(sourceFile, specifier)+1]
	prefix := ""
	if strings.HasPrefix(specifier.Text(), "node:") {
		prefix = "node:"
	}
	semicolon := semicolonOf(text, anchor, sourceFile)
	isCJS := ast.IsVariableStatement(anchor) || ast.IsImportEqualsDeclaration(anchor)
	lines := make([]string, 0, len(namesByModule.entries))
	for _, entry := range namesByModule.entries {
		quoted := quote + prefix + entry.moduleName + quote
		list := strings.Join(entry.names, ", ")
		if isCJS {
			lines = append(lines, "const { "+list+" } = require("+quoted+")"+semicolon)
		} else {
			lines = append(lines, "import { "+list+" } from "+quoted+semicolon)
		}
	}
	return linesAfter(text, anchor, sourceFile, lines), true
}

func usedElsewhere(sourceFile *ast.SourceFile, name string, skipped []*ast.Node) bool {
	used := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if used || node == nil {
			return
		}
		if ast.IsIdentifier(node) && node.Text() == name && !slices.Contains(skipped, node) {
			parent := tsx.Parent(node)
			isMember := parent != nil && ast.IsPropertyAccessExpression(parent) && parent.Name() == node
			isKey := parent != nil && ((ast.IsPropertyAssignment(parent) && parent.Name() == node) ||
				((ast.IsBindingElement(parent) || ast.IsImportSpecifier(parent)) && parent.PropertyName() == node))
			if !isMember && !isKey {
				used = true
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	return used
}

func findRequiredBinding(declaration *ast.Node, localName string) *requiredBinding {
	init := declaration.Initializer()
	name := declaration.Name()
	if name == nil || !ast.IsObjectBindingPattern(name) || init == nil || !ast.IsCallExpression(init) {
		return nil
	}
	if requiredModuleName(init) == "" {
		return nil
	}
	elements := name.AsBindingPattern().Elements.Nodes
	for _, candidate := range elements {
		if ast.IsIdentifier(candidate.Name()) && candidate.Name().Text() == localName {
			return &requiredBinding{element: candidate, pattern: name, initializer: init}
		}
	}
	return nil
}

func firstRequiredBinding(statement *ast.Node, localName string) *requiredBinding {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if req := findRequiredBinding(declaration, localName); req != nil {
			return req
		}
	}
	return nil
}

func findBindingDeclaration(sourceFile *ast.SourceFile, localName string) *bindingDeclaration {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) {
			clause := statement.AsImportDeclaration().ImportClause
			if clause == nil {
				continue
			}
			bindings := clause.AsImportClause().NamedBindings
			if bindings == nil || !ast.IsNamedImports(bindings) {
				continue
			}
			elements := bindings.AsNamedImports().Elements.Nodes
			for _, candidate := range elements {
				if candidate.Name().Text() == localName {
					return &bindingDeclaration{
						statement: statement,
						element:   candidate,
						elements:  elements,
						specifier: statement.AsImportDeclaration().ModuleSpecifier,
					}
				}
			}
		} else if ast.IsVariableStatement(statement) {
			req := firstRequiredBinding(statement, localName)
			if req == nil {
				continue
			}
			if len(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 {
				return nil
			}
			return &bindingDeclaration{
				statement: statement,
				element:   req.element,
				elements:  req.pattern.AsBindingPattern().Elements.Nodes,
				specifier: req.initializer.Arguments()[0],
			}
		}
	}
	return nil
}

func swappedImportEdits(sourceFile *ast.SourceFile, calleeName *ast.Node, promiseName string, needsImport bool) []sitefix.Edit {
	localName := calleeName.Text()
	found := findBindingDeclaration(sourceFile, localName)
	if found == nil || usedElsewhere(sourceFile, localName, []*ast.Node{calleeName, found.element.Name()}) {
		return nil
	}
	statement := found.statement
	element := found.element
	elements := found.elements
	specifier := found.specifier
	text := sourceFile.Text()
	if !ast.IsStringLiteralLike(specifier) {
		return nil
	}
	quote := text[fixkit.Start(sourceFile, specifier) : fixkit.Start(sourceFile, specifier)+1]
	promisesModule := quote + specifier.Text() + "/promises" + quote
	semicolon := semicolonOf(text, statement, sourceFile)
	added := "const { " + promiseName + " } = require(" + promisesModule + ")" + semicolon
	if ast.IsImportDeclaration(statement) {
		added = "import { " + promiseName + " } from " + promisesModule + semicolon
	}
	statementStart := fixkit.Start(sourceFile, statement)
	var clause *ast.ImportClause
	if ast.IsImportDeclaration(statement) && statement.AsImportDeclaration().ImportClause != nil {
		clause = statement.AsImportDeclaration().ImportClause.AsImportClause()
	}
	if len(elements) == 1 && (clause == nil || clause.Name() == nil) {
		if needsImport {
			return []sitefix.Edit{{Start: statementStart, End: statement.End(), NewText: added}}
		}
		return []sitefix.Edit{wholeLine(text, sitefix.Edit{Start: statementStart, End: statement.End()})}
	}
	index := slices.Index(elements, element)
	var removal sitefix.Edit
	if len(elements) == 1 && clause != nil && clause.Name() != nil && clause.NamedBindings != nil {
		removal = sitefix.Edit{Start: clause.Name().End(), End: clause.NamedBindings.End()}
	} else if index < len(elements)-1 {
		removal = sitefix.Edit{Start: fixkit.Start(sourceFile, element), End: fixkit.Start(sourceFile, elements[index+1])}
	} else {
		removal = sitefix.Edit{Start: elements[index-1].End(), End: element.End()}
	}
	if !needsImport {
		return []sitefix.Edit{removal}
	}
	return []sitefix.Edit{removal, linesAfter(text, statement, sourceFile, []string{added})}
}

func wholeLine(text string, edit sitefix.Edit) sitefix.Edit {
	lineBegin := 0
	if edit.Start > 0 {
		lineBegin = strings.LastIndexByte(text[:edit.Start], '\n') + 1
	}
	nextBreak := strings.IndexByte(text[edit.End:], '\n')
	lineFinish := len(text)
	if nextBreak != -1 {
		lineFinish = edit.End + nextBreak + 1
	}
	if jskit.Trim(text[lineBegin:edit.Start]) != "" || jskit.Trim(text[edit.End:lineFinish]) != "" {
		return edit
	}
	return sitefix.Edit{Start: lineBegin, End: lineFinish}
}

// newImportInsertion mirrors lib/shared/fix/import-text-edits.ts newImportInsertion.
func newImportInsertion(text string, source *ast.SourceFile, existingImports []*ast.Node, lines []string) sitefix.Edit {
	lineBreak := "\n"
	if strings.Contains(text, "\r\n") {
		lineBreak = "\r\n"
	}
	joined := strings.Join(lines, lineBreak)
	if len(existingImports) > 0 {
		last := existingImports[len(existingImports)-1]
		return sitefix.Edit{Start: last.End(), End: last.End(), NewText: lineBreak + joined}
	}
	var lastDirective *ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsExpressionStatement(stmt) || !ast.IsStringLiteralLike(stmt.AsExpressionStatement().Expression) {
			break
		}
		lastDirective = stmt
	}
	if lastDirective != nil {
		return sitefix.Edit{Start: lastDirective.End(), End: lastDirective.End(), NewText: lineBreak + joined}
	}
	start := 0
	if m := importPreambleRe.Exec(text); m != nil {
		start = m.End()
	}
	return sitefix.Edit{Start: start, End: start, NewText: joined + lineBreak}
}
