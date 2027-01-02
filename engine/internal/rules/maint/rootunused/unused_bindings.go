package rootunused

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ImportBinding is one name an import declaration brings into the file; Anchor is the node a fix removes.
type ImportBinding struct {
	Name string
	// Identifier is the local name the import declares.
	Identifier  *ast.Node
	Anchor      *ast.Node
	Declaration *ast.Node
}

// Local declarations only need to know whether a second non-property occurrence
// exists. Imports also need the nodes to check whether a local shadows a reference.
type fileFacts struct {
	occurrences          map[string]int
	imports              []ImportBinding
	importReferences     map[string][]*ast.Node
	variableDeclarations []*ast.Node
	functionDeclarations []*ast.Node
	hasJsx               bool
	hasJsxFragment       bool
	jsxFactories         *jskit.Set[string]
	hasDynamicScope      bool
	// jsDocText is every `/** */` block joined, so a name is searched for in one string instead of per binding.
	jsDocText string
	// hoistedVarsByBody is hoistedVarsByBody of the TS module (a WeakMap keyed by function body). It lives with the
	// facts of one file because Go has no package-level mutable state; the TS module cache only avoids recomputing.
	hoistedVarsByBody map[*ast.Node]map[string]bool
}

// jsDocBlocksOf is the `/** ... */` blocks of the text joined with newlines: the matches of /\/\*\*[\s\S]*?\*\//g.
func jsDocBlocksOf(text string) string {
	if !strings.Contains(text, "/**") {
		return ""
	}
	blocks := []string{}
	for position := 0; position < len(text); {
		opening := strings.Index(text[position:], "/**")
		if opening < 0 {
			break
		}
		opening += position
		closing := strings.Index(text[opening+3:], "*/")
		if closing < 0 {
			// Every later start has even less text to close it.
			break
		}
		blockEnd := opening + 3 + closing + 2
		blocks = append(blocks, text[opening:blockEnd])
		position = blockEnd
	}
	return strings.Join(blocks, "\n")
}

var bindingFactKinds = maintanalysis.KindsOf(ast.KindIdentifier, ast.KindVariableDeclaration, ast.KindFunctionDeclaration,
	ast.KindJsxFragment, ast.KindJsxElement, ast.KindJsxSelfClosingElement, ast.KindCallExpression, ast.KindWithStatement)

func gatherFacts(reading *maintanalysis.SourceReading) *fileFacts {
	sourceFile := reading.Source
	facts := &fileFacts{
		occurrences:       make(map[string]int, len(sourceFile.Identifiers)),
		imports:           make([]ImportBinding, 0, len(sourceFile.Imports())),
		jsDocText:         jsDocBlocksOf(sourceFile.Text()),
		hoistedVarsByBody: map[*ast.Node]map[string]bool{},
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) {
			facts.imports = appendImportBindings(facts.imports, statement)
		}
	}
	facts.importReferences = make(map[string][]*ast.Node, len(facts.imports))
	for _, binding := range facts.imports {
		facts.importReferences[binding.Name] = nil
	}
	reading.EachNode(bindingFactKinds, func(node *ast.Node) {
		switch {
		case ast.IsIdentifier(node):
			name := node.Text()
			if namesMember(node) || (ast.IsJsxTagName(node) && scanner.IsIntrinsicJsxName(name)) {
				return
			}
			facts.occurrences[name]++
			if references, imported := facts.importReferences[name]; imported {
				facts.importReferences[name] = append(references, node)
			}
		case ast.IsVariableDeclaration(node):
			facts.variableDeclarations = append(facts.variableDeclarations, node)
		case ast.IsFunctionDeclaration(node):
			facts.functionDeclarations = append(facts.functionDeclarations, node)
		case ast.IsJsxFragment(node):
			facts.hasJsx = true
			facts.hasJsxFragment = true
		case ast.IsJsxElement(node) || ast.IsJsxSelfClosingElement(node):
			facts.hasJsx = true
		case ast.IsCallExpression(node) && !ast.IsOptionalChain(node):
			// Only direct eval can read locals. Parentheses and TypeScript assertions preserve it.
			target := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
			if ast.IsIdentifier(target) && target.Text() == "eval" {
				facts.hasDynamicScope = true
			}
		case ast.IsWithStatement(node):
			facts.hasDynamicScope = true
		}
	})
	return facts
}

// factsOf: every finding of a file asks for the same facts, so one pass serves them all. The TS keeps them in a
// WeakMap by source file; CheckUnusedBindings here passes one result to every step instead, since the Go package may
// not hold a package-level cache.
func factsOf(reading *maintanalysis.SourceReading, options *core.CompilerOptions) *fileFacts {
	facts := gatherFacts(reading)
	if facts.hasJsx && !facts.hasDynamicScope {
		facts.jsxFactories = maintanalysis.JsxFactoryNames(reading.Source, options, facts.hasJsxFragment)
	}
	return facts
}

func (facts *fileFacts) usedByJSX(name string) bool {
	return facts.jsxFactories != nil && facts.jsxFactories.Has(name)
}

// namesMember: `order.total`, `{ total: 1 }`, `{ total: sum } = order`, `Ns.Total`, `<Row total={1} />` and member
// names name a property, never a binding in scope.
func namesMember(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	switch {
	case ast.IsPropertyAccessExpression(parent):
		return parent.Name() == identifier
	case ast.IsQualifiedName(parent):
		return parent.AsQualifiedName().Right == identifier
	case ast.IsBindingElement(parent):
		return parent.AsBindingElement().PropertyName == identifier
	case ast.IsJsxAttribute(parent):
		return parent.Name() == identifier
	}
	return (ast.IsPropertyAssignment(parent) ||
		ast.IsMethodDeclaration(parent) ||
		ast.IsPropertyDeclaration(parent) ||
		ast.IsPropertySignatureDeclaration(parent) ||
		ast.IsMethodSignatureDeclaration(parent) ||
		ast.IsGetAccessorDeclaration(parent) ||
		ast.IsSetAccessorDeclaration(parent) ||
		ast.IsEnumMember(parent)) &&
		parent.Name() == identifier
}

// declaresBinding: the name a parameter, variable, function or class declaration introduces.
func declaresBinding(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	return (ast.IsParameterDeclaration(parent) ||
		ast.IsVariableDeclaration(parent) ||
		ast.IsBindingElement(parent) ||
		ast.IsFunctionDeclaration(parent) ||
		ast.IsFunctionExpression(parent) ||
		ast.IsClassDeclaration(parent) ||
		ast.IsClassExpression(parent)) &&
		parent.Name() == identifier
}

func bindsName(name *ast.Node, text string) bool {
	for _, binding := range architecture.BindingNames(name) {
		if binding.Text() == text {
			return true
		}
	}
	return false
}

func statementDeclares(statement *ast.Node, text string) bool {
	if ast.IsVariableStatement(statement) {
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if bindsName(declaration.Name(), text) {
				return true
			}
		}
		return false
	}
	if !ast.IsFunctionDeclaration(statement) && !ast.IsClassDeclaration(statement) && !ast.IsEnumDeclaration(statement) {
		return false
	}
	name := statement.Name()
	return name != nil && name.Text() == text
}

// insideParameterScope: decorators and computed member names run outside the function, so its parameters reach only the
// body and parameter initializers. `via` is the child the climb came from, `viaChild` the one below it.
func insideParameterScope(scope *ast.Node, via *ast.Node, viaChild *ast.Node) bool {
	if declaredType := tsx.DeclaredType(scope); declaredType != nil && via == declaredType {
		return true
	}
	if body := scope.Body(); body != nil && via == body {
		return true
	}
	return ast.IsParameterDeclaration(via) && !ast.IsDecorator(viaChild)
}

// hoistedVarNames: the names a `var` declares anywhere in a function body, outside nested functions and class static
// blocks, since each binds its name for the whole body.
func hoistedVarNames(facts *fileFacts, body *ast.Node) map[string]bool {
	if cached, found := facts.hoistedVarsByBody[body]; found {
		return cached
	}
	names := map[string]bool{}
	// An explicit stack, since a body can hold an operator chain thousands deep.
	maintanalysis.SearchNodes(body, func(node *ast.Node) model.WalkStep {
		if ast.IsFunctionLike(node) || ast.IsClassStaticBlockDeclaration(node) {
			return model.WalkStepSkipChildren
		}
		if ast.IsVariableDeclarationList(node) && node.LoadFlags()&ast.NodeFlagsBlockScoped == 0 {
			for _, declaration := range node.AsVariableDeclarationList().Declarations.Nodes {
				for _, binding := range architecture.BindingNames(declaration.Name()) {
					names[binding.Text()] = true
				}
			}
		}
		return model.WalkStepContinue
	})
	facts.hoistedVarsByBody[body] = names
	return names
}

func clausesDeclare(caseBlock *ast.Node, text string) bool {
	for _, clause := range caseBlock.AsCaseBlock().Clauses.Nodes {
		for _, statement := range clause.Statements() {
			if statementDeclares(statement, text) {
				return true
			}
		}
	}
	return false
}

// scopeDeclares: whether this node, below the module scope, declares `text` for the code it contains. Unknown
// scopes answer no, which keeps the import counted as used. Parameter initializers run before the
// body, so a body `var` hides the import only from the body.
func scopeDeclares(facts *fileFacts, scope *ast.Node, text string, via *ast.Node, viaChild *ast.Node) bool {
	if ast.IsFunctionLike(scope) {
		if !insideParameterScope(scope, via, viaChild) {
			return false
		}
		if ast.IsFunctionExpression(scope) {
			if name := scope.Name(); name != nil && name.Text() == text {
				return true
			}
		}
		if body := scope.Body(); body != nil && via == body && hoistedVarNames(facts, body)[text] {
			return true
		}
		for _, parameter := range tsx.Parameters(scope) {
			if bindsName(parameter.Name(), text) {
				return true
			}
		}
		return false
	}
	if ast.IsClassStaticBlockDeclaration(scope) {
		return hoistedVarNames(facts, scope.AsClassStaticBlockDeclaration().Body)[text]
	}
	if ast.IsClassExpression(scope) {
		name := scope.Name()
		return name != nil && name.Text() == text
	}
	if ast.IsCatchClause(scope) {
		variableDeclaration := scope.AsCatchClause().VariableDeclaration
		return variableDeclaration != nil && bindsName(variableDeclaration.Name(), text)
	}
	if ast.IsForStatement(scope) || ast.IsForInStatement(scope) || ast.IsForOfStatement(scope) {
		initializer := scope.Initializer()
		if initializer == nil || !ast.IsVariableDeclarationList(initializer) {
			return false
		}
		for _, declaration := range initializer.AsVariableDeclarationList().Declarations.Nodes {
			if bindsName(declaration.Name(), text) {
				return true
			}
		}
		return false
	}
	if ast.IsBlock(scope) {
		for _, statement := range tsx.Statements(scope) {
			if statementDeclares(statement, text) {
				return true
			}
		}
		return false
	}
	if ast.IsCaseBlock(scope) {
		return clausesDeclare(scope, text)
	}
	return false
}

func shadowedLocally(facts *fileFacts, reference *ast.Node) bool {
	viaChild := reference
	via := reference
	for scope := tsx.Parent(reference); !ast.IsSourceFile(scope); scope = tsx.Parent(scope) {
		if scopeDeclares(facts, scope, reference.Text(), via, viaChild) {
			return true
		}
		viaChild = via
		via = scope
	}
	return false
}

func infersName(node *ast.Node, name string) bool {
	if ast.IsInferTypeNode(node) {
		return node.AsInferTypeNode().TypeParameter.Name().Text() == name
	}
	if ast.IsConditionalTypeNode(node) {
		return false
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return infersName(child, name) })
}

func shadowedTypeReference(identifier *ast.Node) bool {
	if !ast.IsTypeReferenceNode(tsx.Parent(identifier)) {
		return false
	}
	for child := identifier; tsx.Parent(child) != nil; child = tsx.Parent(child) {
		scope := tsx.Parent(child)
		if ast.IsMappedTypeNode(scope) {
			typeParameter := scope.AsMappedTypeNode().TypeParameter
			if typeParameter != child && typeParameter.Name().Text() == identifier.Text() {
				return true
			}
		}
		if ast.IsConditionalTypeNode(scope) {
			conditional := scope.AsConditionalTypeNode()
			if conditional.TrueType == child && infersName(conditional.ExtendsType, identifier.Text()) {
				return true
			}
		}
	}
	return tsx.FindAncestor(tsx.Parent(identifier), func(scope *ast.Node) bool {
		if !ast.IsFunctionLike(scope) &&
			!ast.IsClassLike(scope) &&
			!ast.IsTypeAliasDeclaration(scope) &&
			!ast.IsInterfaceDeclaration(scope) {
			return false
		}
		for _, parameter := range tsx.WithoutReparsed(scope.TypeParameters()) {
			if parameter.Name().Text() == identifier.Text() {
				return true
			}
		}
		return false
	}) != nil
}

// readsImport: value parameters do not hide type references. Generic parameters do.
func readsImport(facts *fileFacts, occurrence *ast.Node) bool {
	if declaresBinding(occurrence) {
		return false
	}
	parent := tsx.Parent(occurrence)
	if ast.IsTypeParameterDeclaration(parent) && parent.Name() == occurrence {
		return false
	}
	if shadowedTypeReference(occurrence) {
		return false
	}
	if ast.IsImportSpecifier(parent) && parent.AsImportSpecifier().PropertyName == occurrence {
		return false
	}
	if ast.IsExportSpecifier(parent) {
		if parent.Parent.Parent.AsExportDeclaration().ModuleSpecifier != nil {
			return false
		}
		referenced := parent.AsExportSpecifier().PropertyName
		if referenced == nil {
			referenced = parent.Name()
		}
		return referenced == occurrence
	}
	if ast.IsLabeledStatement(parent) || ast.IsBreakStatement(parent) || ast.IsContinueStatement(parent) {
		return false
	}
	typeNode := tsx.FindAncestor(occurrence, ast.IsTypeNode)
	return (typeNode != nil && !ast.IsTypeQueryNode(typeNode)) || !shadowedLocally(facts, occurrence)
}

// mentionedInJsDoc: a JavaScript file can use a name from a JSDoc type, `{@link}` or `@see`, which no identifier
// shows. It is the test of /(?<![\w$])NAME(?![\w$])/ on the joined blocks, written as a scan so that the pattern needs no
// escaping (escapeForPattern of the TS has no use here) and no per-name compilation. \w is ASCII only without the
// u flag, and a UTF-8 continuation byte is never one.
func mentionedInJsDoc(facts *fileFacts, name string) bool {
	if facts.jsDocText == "" {
		return false
	}
	text := facts.jsDocText
	for position := 0; position <= len(text); {
		found := strings.Index(text[position:], name)
		if found < 0 {
			return false
		}
		start := position + found
		end := start + len(name)
		if (start == 0 || !isWordOrDollarByte(text[start-1])) && (end >= len(text) || !isWordOrDollarByte(text[end])) {
			return true
		}
		position = start + 1
	}
	return false
}

func isWordOrDollarByte(character byte) bool {
	return character == '$' || character == '_' ||
		(character >= '0' && character <= '9') ||
		(character >= 'a' && character <= 'z') ||
		(character >= 'A' && character <= 'Z')
}

// ImportBindingsOf is importBindingsOf.
func ImportBindingsOf(declaration *ast.Node) []ImportBinding {
	return appendImportBindings([]ImportBinding{}, declaration)
}

func appendImportBindings(bindings []ImportBinding, declaration *ast.Node) []ImportBinding {
	clause := declaration.AsImportDeclaration().ImportClause
	if clause == nil {
		return bindings
	}
	if name := clause.Name(); name != nil {
		bindings = append(bindings, ImportBinding{Name: name.Text(), Identifier: name, Anchor: name, Declaration: declaration})
	}
	named := clause.AsImportClause().NamedBindings
	if named != nil && ast.IsNamespaceImport(named) {
		bindings = append(bindings, ImportBinding{Name: named.Name().Text(), Identifier: named.Name(), Anchor: named, Declaration: declaration})
	}
	if named != nil && ast.IsNamedImports(named) {
		for _, element := range named.AsNamedImports().Elements.Nodes {
			bindings = append(bindings, ImportBinding{Name: element.Name().Text(), Identifier: element.Name(), Anchor: element, Declaration: declaration})
		}
	}
	return bindings
}

func skippedSource(sourceFile *ast.SourceFile, file string, generated bool) bool {
	return generated ||
		sharedmisc.IsVendoredMinified(file) ||
		maintanalysis.IsVendoredOrSamplePath(file) ||
		maintanalysis.IsBundledLibrary(sourceFile)
}

// unusedImportBindings: imports whose local name is referenced nowhere in the file. Only top-level imports count, so
// `declare module` blocks are left alone. Direct eval and `with` can read an import by name, so a file
// using either reports none.
func unusedImportBindings(known *fileFacts) []ImportBinding {
	if known.hasDynamicScope {
		return []ImportBinding{}
	}
	unused := []ImportBinding{}
	for _, binding := range known.imports {
		if known.usedByJSX(binding.Name) {
			continue
		}
		read := false
		for _, occurrence := range known.importReferences[binding.Name] {
			if occurrence != binding.Identifier && readsImport(known, occurrence) {
				read = true
				break
			}
		}
		if !read && !mentionedInJsDoc(known, binding.Name) {
			unused = append(unused, binding)
		}
	}
	return unused
}

// UnusedImportBindings is unusedImportBindings (exported by the TS module).
func UnusedImportBindings(sourceFile *ast.SourceFile, options *core.CompilerOptions) []ImportBinding {
	return unusedImportBindings(factsOf(maintanalysis.ReadSource(sourceFile), options))
}

func isAmbient(statement *ast.Node) bool {
	return tsx.FindAncestor(statement, func(candidate *ast.Node) bool {
		return tsx.HasModifier(candidate, ast.KindDeclareKeyword)
	}) != nil
}

// hasModuleScope is ts.isExternalModule(sourceFile) || /\.[cm][jt]s$/i.test(sourceFile.fileName).
func hasModuleScope(sourceFile *ast.SourceFile) bool {
	if ast.IsExternalModule(sourceFile) {
		return true
	}
	fileName := sourceFile.FileName()
	if len(fileName) < 4 {
		return false
	}
	tail := []byte(fileName[len(fileName)-4:])
	for index, character := range tail {
		if character >= 'A' && character <= 'Z' {
			tail[index] = character + ('a' - 'A')
		}
	}
	return tail[0] == '.' && (tail[1] == 'c' || tail[1] == 'm') && (tail[2] == 'j' || tail[2] == 't') && tail[3] == 's'
}

// reportableLocalName: the declared name when this is a plain local nothing outside the file can read.
func reportableLocalName(declaration *ast.Node, moduleScope bool) *ast.Node {
	list := tsx.Parent(declaration)
	name := declaration.Name()
	if !ast.IsIdentifier(name) || strings.HasPrefix(name.Text(), "_") {
		return nil
	}
	if !ast.IsVariableDeclarationList(list) || list.LoadFlags()&ast.NodeFlagsUsing != 0 {
		return nil
	}
	statement := tsx.Parent(list)
	if !ast.IsVariableStatement(statement) || isAmbient(statement) {
		return nil
	}
	if tsx.HasModifier(statement, ast.KindExportKeyword) {
		return nil
	}
	if !moduleScope {
		// Script globals remain visible to other files. A nested var escapes plain blocks.
		scope := tsx.Parent(statement)
		if list.LoadFlags()&ast.NodeFlagsBlockScoped == 0 {
			scope = tsx.FindAncestor(scope, func(node *ast.Node) bool {
				return ast.IsSourceFile(node) || ast.IsFunctionLike(node) || ast.IsClassStaticBlockDeclaration(node) || ast.IsModuleBlock(node)
			})
		}
		if ast.IsSourceFile(scope) {
			return nil
		}
	}
	return name
}

// locationOf is the file, line and column of the node as a finding starts: file, line, column.
func locationOf(sourceFile *ast.SourceFile, node *ast.Node) (line int, column int) {
	zeroBasedLine, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
	return zeroBasedLine + 1, character + 1
}

func unusedLocalFindings(sourceFile *ast.SourceFile, file string, facts *fileFacts) []*rule.Finding {
	if facts.hasDynamicScope {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	moduleScope := hasModuleScope(sourceFile)
	for _, declaration := range facts.variableDeclarations {
		identifier := reportableLocalName(declaration, moduleScope)
		if identifier == nil {
			continue
		}
		if facts.occurrences[identifier.Text()] > 1 {
			continue
		}
		name := identifier.Text()
		if facts.usedByJSX(name) || mentionedInJsDoc(facts, name) {
			continue
		}
		line, column := locationOf(sourceFile, identifier)
		findings = append(findings, rule.NewFinding(file, line, column, "unused-local-variable",
			"'"+name+"' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."))
	}
	return findings
}

func isPrivateFunction(declaration *ast.Node, sourceFile *ast.SourceFile) bool {
	if declaration.Body() == nil || isAmbient(declaration) || tsx.HasModifier(declaration, ast.KindExportKeyword) {
		return false
	}
	scope := tsx.Parent(declaration)
	if scope == sourceFile.AsNode() {
		return hasModuleScope(sourceFile)
	}
	// Block-level function declarations have special hoisting behavior in sloppy scripts.
	return ast.IsBlock(scope) && ast.IsFunctionLike(tsx.Parent(scope))
}

func unusedFunctionFindings(sourceFile *ast.SourceFile, file string, facts *fileFacts) []*rule.Finding {
	if facts.hasDynamicScope || len(facts.functionDeclarations) == 0 {
		return []*rule.Finding{}
	}
	probes := typeProbeFunctions(sourceFile)
	findings := []*rule.Finding{}
	var comments []string
	commentsRead := false
	for _, declaration := range facts.functionDeclarations {
		name := declaration.Name()
		if name == nil || strings.HasPrefix(name.Text(), "_") {
			continue
		}
		if facts.occurrences[name.Text()] > 1 {
			continue
		}
		if facts.usedByJSX(name.Text()) ||
			mentionedInJsDoc(facts, name.Text()) ||
			!isPrivateFunction(declaration, sourceFile) {
			continue
		}
		line, column := locationOf(sourceFile, name)
		finding := rule.NewFinding(file, line, column, "unused-local-function",
			"'"+name.Text()+"' is a local function with no references. Remove the declaration if it is not needed.")
		finding.SetIf(probes[declaration], "contextualReason", typeProbeReason)
		if !commentsRead {
			comments, commentsRead = blockComments(sourceFile), true
		}
		finding.SetIf(!probes[declaration] && calledInComments(comments, name.Text()), "contextualReason", commentedCallReason)
		finding.SetIf(!probes[declaration] && holdsOnlyCompileChecks(sourceFile, declaration), "contextualReason", compileCheckReason)
		findings = append(findings, finding)
	}
	return findings
}

func unusedImportFindings(sourceFile *ast.SourceFile, file string, facts *fileFacts) []*rule.Finding {
	findings := []*rule.Finding{}
	for _, binding := range unusedImportBindings(facts) {
		line, column := locationOf(sourceFile, binding.Anchor)
		findings = append(findings, rule.NewFinding(file, line, column, "unused-import",
			"'"+binding.Name+"' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."))
	}
	return findings
}

// CheckUnusedBindings is checkUnusedBindings.
// TypeScript reports unused bindings itself under `noUnusedLocals`, so reporting them here would
// duplicate its diagnostics.
func CheckUnusedBindings(sourceFile *ast.SourceFile, file string, options *core.CompilerOptions) []*rule.Finding {
	if (options != nil && options.NoUnusedLocals == core.TSTrue) || sourceFile.IsDeclarationFile {
		return []*rule.Finding{}
	}
	return CheckUnusedBindingsOf(maintanalysis.ReadSource(sourceFile), file, options, analysis.GeneratedSource(sourceFile, file))
}

// CheckUnusedBindingsOf is CheckUnusedBindings for a caller that already knows analysis.GeneratedSource of the file.
func CheckUnusedBindingsOf(reading *maintanalysis.SourceReading, file string, options *core.CompilerOptions, generated bool) []*rule.Finding {
	sourceFile := reading.Source
	if (options != nil && options.NoUnusedLocals == core.TSTrue) || sourceFile.IsDeclarationFile || skippedSource(sourceFile, file, generated) {
		return []*rule.Finding{}
	}
	isDisabled := reading.EslintDisabledLines(maintanalysis.NO_UNUSED_RULES, false)
	facts := factsOf(reading, options)
	candidates := unusedImportFindings(sourceFile, file, facts)
	candidates = append(candidates, unusedLocalFindings(sourceFile, file, facts)...)
	candidates = append(candidates, unusedFunctionFindings(sourceFile, file, facts)...)
	findings := []*rule.Finding{}
	for _, finding := range candidates {
		if !isDisabled(finding.Line()) {
			findings = append(findings, finding)
		}
	}
	return findings
}
