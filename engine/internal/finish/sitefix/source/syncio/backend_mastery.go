package syncio

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const requestBatchSize = 8

var (
	compressionModules = jskit.NewSet("compression", "shrink-ray-current", "@fastify/compress")
	assignmentOps      = map[ast.Kind]bool{
		ast.KindEqualsToken:                   true,
		ast.KindPlusEqualsToken:               true,
		ast.KindMinusEqualsToken:              true,
		ast.KindAsteriskEqualsToken:           true,
		ast.KindSlashEqualsToken:              true,
		ast.KindAmpersandAmpersandEqualsToken: true,
		ast.KindBarBarEqualsToken:             true,
		ast.KindQuestionQuestionEqualsToken:   true,
	}
)

func isSequentialLoop(node *ast.Node) bool {
	return ast.IsForOfStatement(node) || ast.IsForStatement(node) || ast.IsWhileStatement(node) || ast.IsDoStatement(node)
}

func nearestLoop(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil && !ast.IsFunctionLike(current); current = tsx.Parent(current) {
		if isSequentialLoop(current) {
			return current
		}
	}
	return nil
}

func escapesIteration(node *ast.Node) bool {
	if node == nil || ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsReturnStatement(node) || ast.IsBreakStatement(node) || ast.IsContinueStatement(node) || ast.IsYieldExpression(node) {
		return true
	}
	escaped := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !escaped && escapesIteration(child) {
			escaped = true
		}
	})
	return escaped
}

func isPlainConstItem(loop *ast.Node) bool {
	init := loop.AsForInOrOfStatement().Initializer
	if init == nil || !ast.IsVariableDeclarationList(init) {
		return false
	}
	declList := init.AsVariableDeclarationList()
	if len(declList.Declarations.Nodes) == 0 {
		return false
	}
	declaration := declList.Declarations.Nodes[0]
	return declList.Flags&ast.NodeFlagsConst != 0 && ast.IsIdentifier(declaration.Name())
}

func sequentialHttpFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	text := sourceFile.Text()
	loop := nearestLoop(input.Node)
	if loop == nil || !ast.IsForOfStatement(loop) || loop.AsForInOrOfStatement().AwaitModifier != nil || !isPlainConstItem(loop) {
		return nil
	}
	forOf := loop.AsForInOrOfStatement()
	if !ast.IsBlock(forOf.Statement) || escapesIteration(forOf.Statement) {
		return nil
	}
	loopStart := fixkit.Start(sourceFile, loop)
	if fixkit.HasCommentBetween(text, loopStart, loop.End()) {
		return nil
	}
	if !ast.IsVariableDeclarationList(forOf.Initializer) {
		return nil
	}
	itemName := fixkit.TextOf(sourceFile, forOf.Initializer.AsVariableDeclarationList().Declarations.Nodes[0].Name())
	collection := fixkit.TextOf(sourceFile, forOf.Expression)
	body := fixkit.TextOf(sourceFile, forOf.Statement)
	items, ok := fixkit.FreshName(sourceFile, "requestItems", nil)
	if !ok {
		return nil
	}
	offset, ok := fixkit.FreshName(sourceFile, "requestOffset", nil)
	if !ok {
		return nil
	}
	indent := fixkit.IndentationAt(text, loopStart)
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	batch := strconv.Itoa(requestBatchSize)
	replacement := strings.Join([]string{
		"{",
		"  const " + items + " = Array.from(" + collection + ");",
		"  for (let " + offset + " = 0; " + offset + " < " + items + ".length; " + offset + " += " + batch + ") {",
		"    await Promise.all(" + items + ".slice(" + offset + ", " + offset + " + " + batch + ").map(async (" + itemName + ") => " + body + "));",
		"  }",
		"}",
	}, newline+indent)
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: loopStart, End: loop.End(), NewText: replacement}},
		Note:  "Runs up to " + batch + " requests concurrently. Verify the service rate limits and the cost of materializing the iterable.",
	}
}

func requireSpecifier(node *ast.Node) (string, bool) {
	if !ast.IsIdentifier(node.Expression()) || node.Expression().Text() != "require" || len(node.Arguments()) != 1 {
		return "", false
	}
	arg := node.Arguments()[0]
	if !ast.IsStringLiteralLike(arg) {
		return "", false
	}
	return arg.Text(), true
}

func isDefaultImport(spec *ast.ImportSpecifier) bool {
	if spec.PropertyName != nil {
		return spec.PropertyName.Text() == "default"
	}
	return spec.Name().Text() == "default"
}

func collectImportBindings(statement *ast.Node, bindings *jskit.Set[string]) string {
	imp := statement.AsImportDeclaration()
	if !ast.IsStringLiteralLike(imp.ModuleSpecifier) || !compressionModules.Has(imp.ModuleSpecifier.Text()) {
		return ""
	}
	if imp.ImportClause == nil {
		return ""
	}
	clause := imp.ImportClause.AsImportClause()
	if clause.IsTypeOnly() {
		return ""
	}
	isCompression := imp.ModuleSpecifier.Text() == "compression"
	callable := ""
	if clause.Name() != nil {
		bindings.Add(clause.Name().Text())
		if isCompression {
			callable = clause.Name().Text()
		}
	}
	if clause.NamedBindings != nil && ast.IsNamespaceImport(clause.NamedBindings) {
		bindings.Add(clause.NamedBindings.Name().Text())
		return callable
	}
	if clause.NamedBindings == nil || !ast.IsNamedImports(clause.NamedBindings) {
		return callable
	}
	for _, item := range clause.NamedBindings.AsNamedImports().Elements.Nodes {
		spec := item.AsImportSpecifier()
		if spec.IsTypeOnly {
			continue
		}
		bindings.Add(spec.Name().Text())
		if isCompression && isDefaultImport(spec) && callable == "" {
			callable = spec.Name().Text()
		}
	}
	return callable
}

func collectRequireBindings(statement *ast.Node, appStart int, bindings *jskit.Set[string]) string {
	callable := ""
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		init := declaration.Initializer()
		if init != nil {
			init = ast.SkipOuterExpressions(init, ast.OEKAll)
		}
		if init == nil || !ast.IsCallExpression(init) {
			continue
		}
		required, ok := requireSpecifier(init)
		if !ok || !compressionModules.Has(required) || !ast.IsIdentifier(declaration.Name()) {
			continue
		}
		bindings.Add(declaration.Name().Text())
		if required == "compression" && statement.End() <= appStart && callable == "" {
			callable = declaration.Name().Text()
		}
	}
	return callable
}

func collectCompressionBindings(sourceFile *ast.SourceFile, appStart int) (*jskit.Set[string], string) {
	bindings := jskit.NewSet[string]()
	callableDefault := ""
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		callable := ""
		if ast.IsImportDeclaration(statement) {
			callable = collectImportBindings(statement, bindings)
		} else if ast.IsVariableStatement(statement) {
			callable = collectRequireBindings(statement, appStart, bindings)
		}
		if callableDefault == "" && callable != "" {
			callableDefault = callable
		}
	}
	return bindings, callableDefault
}

func anyNamesBinding(args []*ast.Node, bindings *jskit.Set[string]) bool {
	for _, arg := range args {
		inner := ast.SkipOuterExpressions(arg, ast.OEKAll)
		if ast.IsIdentifier(inner) && bindings.Has(inner.Text()) {
			return true
		}
	}
	return false
}

func hasConfiguredCompression(sourceFile *ast.SourceFile, bindings *jskit.Set[string]) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found || node == nil {
			return
		}
		if ast.IsCallExpression(node) {
			callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
			if required, ok := requireSpecifier(node); ok && compressionModules.Has(required) {
				parent := tsx.Parent(node)
				if parent == nil || !ast.IsVariableDeclaration(parent) {
					found = true
					return
				}
			}
			if ast.IsIdentifier(callee) && bindings.Has(callee.Text()) {
				found = true
				return
			}
			if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "use" && anyNamesBinding(node.Arguments(), bindings) {
				found = true
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	return found
}

func addExpressImportNames(statement *ast.Node, names *jskit.Set[string]) {
	imp := statement.AsImportDeclaration()
	if !ast.IsStringLiteralLike(imp.ModuleSpecifier) || imp.ModuleSpecifier.Text() != "express" {
		return
	}
	if imp.ImportClause == nil {
		return
	}
	clause := imp.ImportClause.AsImportClause()
	if clause.Name() != nil {
		names.Add(clause.Name().Text())
	}
	if clause.NamedBindings != nil && ast.IsNamespaceImport(clause.NamedBindings) {
		names.Add(clause.NamedBindings.Name().Text())
	}
}

func addExpressRequireNames(statement *ast.Node, names *jskit.Set[string]) bool {
	declaredLocally := false
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if !ast.IsIdentifier(declaration.Name()) {
			continue
		}
		if declaration.Name().Text() == "express" {
			declaredLocally = true
		}
		init := declaration.Initializer()
		if init != nil {
			init = ast.SkipOuterExpressions(init, ast.OEKAll)
		}
		if init != nil && ast.IsCallExpression(init) {
			if spec, ok := requireSpecifier(init); ok && spec == "express" {
				names.Add(declaration.Name().Text())
			}
		}
	}
	return declaredLocally
}

func expressFactoryNames(sourceFile *ast.SourceFile) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	declaredLocally := false
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) {
			addExpressImportNames(statement, names)
		} else if ast.IsVariableStatement(statement) {
			if addExpressRequireNames(statement, names) {
				declaredLocally = true
			}
		} else if ast.IsFunctionDeclaration(statement) && statement.Name() != nil && statement.Name().Text() == "express" {
			declaredLocally = true
		}
	}
	if names.Len() == 0 && !declaredLocally {
		names.Add("express")
	}
	return names
}

func isExpressFactoryCall(expression *ast.Node, factories *jskit.Set[string]) bool {
	call := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsIdentifier(callee) {
		return factories.Has(callee.Text())
	}
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "default" &&
		ast.IsIdentifier(callee.Expression()) &&
		factories.Has(callee.Expression().Text())
}

func isNameDeclaration(node *ast.Node, name string) bool {
	if ast.IsVariableDeclaration(node) || ast.IsParameterDeclaration(node) || ast.IsFunctionDeclaration(node) {
		return node.Name() != nil && ast.IsIdentifier(node.Name()) && node.Name().Text() == name
	}
	if ast.IsBindingElement(node) {
		return node.Name() != nil && ast.IsIdentifier(node.Name()) && node.Name().Text() == name
	}
	return false
}

func containsIdentifierNamed(node *ast.Node, name string) bool {
	if ast.IsIdentifier(node) {
		return node.Text() == name
	}
	found := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !found && containsIdentifierNamed(child, name) {
			found = true
		}
	})
	return found
}

func destructuresName(target *ast.Node, name string) bool {
	if !ast.IsArrayLiteralExpression(target) && !ast.IsObjectLiteralExpression(target) {
		return false
	}
	return containsIdentifierNamed(target, name)
}

type appCreation struct {
	statement  *ast.Node
	statements []*ast.Node
	index      int
}

func findUnambiguousAppCreation(sourceFile *ast.SourceFile, listenCall *ast.Node, appName string) *appCreation {
	var declarations []*ast.Node
	hasOtherDeclaration := false
	hasReassignment := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if hasOtherDeclaration || hasReassignment || node == nil {
			return
		}
		if isNameDeclaration(node, appName) {
			if ast.IsVariableDeclaration(node) {
				declarations = append(declarations, node)
			} else {
				hasOtherDeclaration = true
			}
		}
		if ast.IsBinaryExpression(node) && assignmentOps[node.AsBinaryExpression().OperatorToken.Kind] {
			left := ast.SkipOuterExpressions(node.AsBinaryExpression().Left, ast.OEKAll)
			if (ast.IsIdentifier(left) && fixkit.TextOf(sourceFile, left) == appName) || destructuresName(left, appName) {
				hasReassignment = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	if hasOtherDeclaration || hasReassignment || len(declarations) != 1 {
		return nil
	}
	declaration := declarations[0]
	if declaration.Initializer() == nil || !isExpressFactoryCall(declaration.Initializer(), expressFactoryNames(sourceFile)) {
		return nil
	}
	list := tsx.Parent(declaration)
	if list == nil || !ast.IsVariableDeclarationList(list) {
		return nil
	}
	statement := tsx.Parent(list)
	if statement == nil || !ast.IsVariableStatement(statement) {
		return nil
	}
	container := tsx.Parent(statement)
	if container == nil || (!ast.IsSourceFile(container) && !ast.IsBlock(container)) {
		return nil
	}
	if statement.Pos() > listenCall.Pos() || statement.End() > fixkit.Start(sourceFile, listenCall) {
		return nil
	}
	inContainer := false
	for current := listenCall; current != nil; current = tsx.Parent(current) {
		if current == container {
			inContainer = true
			break
		}
	}
	if !inContainer {
		return nil
	}
	statements := tsx.Statements(container)
	index := slices.Index(statements, statement)
	if index < 0 {
		return nil
	}
	for i := 0; i < index; i++ {
		if fixkit.MentionsIdentifier(statements[i], appName) {
			return nil
		}
	}
	decls := list.AsVariableDeclarationList().Declarations.Nodes
	declarationIndex := slices.Index(decls, declaration)
	for i := declarationIndex + 1; i < len(decls); i++ {
		if fixkit.MentionsIdentifier(decls[i], appName) {
			return nil
		}
	}
	return &appCreation{statement: statement, statements: statements, index: index}
}

// declaresRequire: a variable of the statement starts as a require call.
func declaresRequire(statement *ast.Node) bool {
	for _, decl := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		init := decl.Initializer()
		if init != nil {
			init = ast.SkipOuterExpressions(init, ast.OEKAll)
		}
		if init == nil || !ast.IsCallExpression(init) {
			continue
		}
		if _, ok := requireSpecifier(init); ok {
			return true
		}
	}
	return false
}

func compressionImportEdit(sourceFile *ast.SourceFile, text, bindingName, eol string, appStatement *ast.Node) sitefix.Edit {
	stmts := tsx.Statements(sourceFile.AsNode())
	var imports []*ast.Node
	for _, stmt := range stmts {
		if ast.IsImportDeclaration(stmt) {
			imports = append(imports, stmt)
		}
	}
	importLine := "import " + bindingName + " from 'compression';"
	if len(imports) > 0 {
		return fixkit.NewImportInsertion(text, sourceFile, imports, []string{importLine})
	}
	appStart := fixkit.Start(sourceFile, appStatement)
	var allRequires []*ast.Node
	for _, stmt := range stmts {
		if ast.IsVariableStatement(stmt) && declaresRequire(stmt) {
			allRequires = append(allRequires, stmt)
		}
	}
	var requires []*ast.Node
	for _, stmt := range allRequires {
		if stmt.End() <= appStart {
			requires = append(requires, stmt)
		}
	}
	if len(requires) == 0 && (len(allRequires) > 0 || cjsExtensionIRe.Test(sourceFile.FileName()) || requireCallRe.Test(text)) {
		indent := fixkit.IndentationAt(text, appStart)
		return sitefix.Edit{Start: appStart, End: appStart, NewText: "const " + bindingName + " = require('compression');" + eol + indent}
	}
	if len(requires) > 0 {
		lastRequire := requires[len(requires)-1]
		indent := fixkit.IndentationAt(text, fixkit.Start(sourceFile, lastRequire))
		end := fixkit.EndOfLineComments(text, lastRequire.End())
		return sitefix.Edit{
			Start:   end,
			End:     end,
			NewText: eol + indent + "const " + bindingName + " = require('compression');",
		}
	}
	return fixkit.NewImportInsertion(text, sourceFile, imports, []string{importLine})
}

func expressMissingCompressionFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	text := sourceFile.Text()
	listenCall := fixkit.Ancestor(input.Node, func(candidate *ast.Node) bool {
		return ast.IsCallExpression(candidate) &&
			ast.IsPropertyAccessExpression(candidate.Expression()) &&
			candidate.Expression().Name().Text() == "listen"
	})
	if listenCall == nil || !ast.IsCallExpression(listenCall) || !ast.IsPropertyAccessExpression(listenCall.Expression()) {
		return nil
	}
	receiver := ast.SkipOuterExpressions(listenCall.Expression().Expression(), ast.OEKAll)
	if !ast.IsIdentifier(receiver) {
		return nil
	}
	appName := receiver.Text()
	creation := findUnambiguousAppCreation(sourceFile, listenCall, appName)
	if creation == nil {
		return nil
	}
	appStart := fixkit.Start(sourceFile, creation.statement)
	bindings, callableDefault := collectCompressionBindings(sourceFile, appStart)
	if bindings.Len() > 0 && callableDefault == "" {
		return nil
	}
	if hasConfiguredCompression(sourceFile, bindings) {
		return nil
	}
	compressionName := callableDefault
	if compressionName == "" {
		var ok bool
		compressionName, ok = fixkit.FreshName(sourceFile, "compression", nil)
		if !ok {
			return nil
		}
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	indent := fixkit.IndentationAt(text, appStart)
	lineBreak := -1
	if idx := strings.IndexByte(text[creation.statement.End():], '\n'); idx != -1 {
		lineBreak = creation.statement.End() + idx
	}
	hasNext := creation.index+1 < len(creation.statements)
	insertOnNextLine := lineBreak != -1 && (!hasNext || lineBreak < fixkit.Start(sourceFile, creation.statements[creation.index+1]))
	separator := "; "
	if creation.statement.End() > 0 && text[creation.statement.End()-1] == ';' {
		separator = " "
	}
	var edits []sitefix.Edit
	if insertOnNextLine {
		edits = append(edits, sitefix.Edit{
			Start:   lineBreak + 1,
			End:     lineBreak + 1,
			NewText: indent + appName + ".use(" + compressionName + "());" + eol,
		})
	} else {
		edits = append(edits, sitefix.Edit{
			Start:   creation.statement.End(),
			End:     creation.statement.End(),
			NewText: separator + appName + ".use(" + compressionName + "());",
		})
	}
	if callableDefault == "" {
		edits = append(edits, compressionImportEdit(sourceFile, text, compressionName, eol, creation.statement))
	}
	return &sitefix.Result{
		Edits: edits,
		Note:  "Adds `compression()` middleware after Express app creation; verify `compression` is installed and not already handled by a reverse proxy.",
	}
}
