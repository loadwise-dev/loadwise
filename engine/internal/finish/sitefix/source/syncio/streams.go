package syncio

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	pipelineNote = "`await pipeline(...)` destroys every stream when one fails and rejects with the error, so the caller now waits for the copy to finish and must handle that rejection. Check that nothing after this line expected the copy to keep running in the background."
	numberNote   = "Invalid input now gets a 400 response before it is used. Add the range this value may take (for example a maximum page size) to the same check."
)

var (
	streamPromises  = jskit.NewSet("node:stream/promises", "stream/promises")
	numberParsers   = jskit.NewSet("Number", "parseInt", "Number.parseInt")
	requestMembers  = jskit.NewSet("query", "params", "body")
	requireStmtRe   = jsre.MustCompile(`^\s*(?:const|let|var)\s[^=]+=\s*require\(`, "")
	cjsExtensionRe  = jsre.MustCompile(`\.c[jt]s$`, "")
	cjsExtensionIRe = jsre.MustCompile(`\.c[jt]s$`, "i")
	requireCallRe   = jsre.MustCompile(`\brequire\s*\(`, "")
)

func isAsyncNonGenerator(fn *ast.Node) bool {
	if fn == nil {
		return false
	}
	return hasAsyncModifier(fn) && !isGeneratorFunction(fn)
}

func isPipeCall(node *ast.Node) bool {
	return ast.IsCallExpression(node) &&
		ast.IsPropertyAccessExpression(node.Expression()) &&
		node.Expression().Name().Text() == "pipe" &&
		len(node.Arguments()) == 1
}

func pipeChain(call *ast.Node) []*ast.Node {
	var streams []*ast.Node
	current := call
	for isPipeCall(current) {
		if ast.IsOptionalChain(current) {
			return nil
		}
		streams = append([]*ast.Node{current.Arguments()[0]}, streams...)
		current = ast.SkipOuterExpressions(current.Expression().Expression(), ast.OEKAll)
	}
	streams = append([]*ast.Node{current}, streams...)
	return streams
}

func importsPipeline(sourceFile *ast.SourceFile, statement *ast.Node) bool {
	if ast.IsImportDeclaration(statement) {
		imp := statement.AsImportDeclaration()
		if imp.ImportClause == nil || !ast.IsStringLiteral(imp.ModuleSpecifier) || !streamPromises.Has(imp.ModuleSpecifier.Text()) {
			return false
		}
		clause := imp.ImportClause.AsImportClause()
		if clause.IsTypeOnly() || clause.NamedBindings == nil || !ast.IsNamedImports(clause.NamedBindings) {
			return false
		}
		for _, element := range clause.NamedBindings.AsNamedImports().Elements.Nodes {
			spec := element.AsImportSpecifier()
			if !spec.IsTypeOnly &&
				(spec.PropertyName == nil || spec.PropertyName.Text() == "pipeline") &&
				spec.Name().Text() == "pipeline" {
				return true
			}
		}
		return false
	}
	if !ast.IsVariableStatement(statement) {
		return false
	}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		init := declaration.Initializer()
		if init != nil {
			init = ast.SkipOuterExpressions(init, ast.OEKAll)
		}
		isRequire := init != nil &&
			ast.IsCallExpression(init) &&
			ast.IsIdentifier(init.Expression()) &&
			init.Expression().Text() == "require" &&
			len(init.Arguments()) > 0 &&
			ast.IsStringLiteralLike(init.Arguments()[0]) &&
			streamPromises.Has(init.Arguments()[0].Text())
		if !isRequire || !ast.IsObjectBindingPattern(declaration.Name()) {
			continue
		}
		for _, element := range declaration.Name().AsBindingPattern().Elements.Nodes {
			be := element.AsBindingElement()
			if be.DotDotDotToken == nil &&
				(be.PropertyName == nil || fixkit.TextOf(sourceFile, be.PropertyName) == "pipeline") &&
				ast.IsIdentifier(be.Name()) &&
				be.Name().Text() == "pipeline" {
				return true
			}
		}
	}
	return false
}

func isRequireStatement(sourceFile *ast.SourceFile, statement *ast.Node) bool {
	return ast.IsVariableStatement(statement) && requireStmtRe.Test(fixkit.TextOf(sourceFile, statement))
}

func isCommonJs(sourceFile *ast.SourceFile) bool {
	fileName := sourceFile.FileName()
	if cjsExtensionRe.Test(fileName) {
		return true
	}
	if !strings.HasSuffix(fileName, ".js") {
		return false
	}
	hasImport := false
	hasRequire := false
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(stmt) {
			hasImport = true
		}
		if isRequireStatement(sourceFile, stmt) {
			hasRequire = true
		}
	}
	return !hasImport && hasRequire
}

func pipelineImport(sourceFile *ast.SourceFile) sitefix.Edit {
	commonJs := isCommonJs(sourceFile)
	line := "import { pipeline } from 'node:stream/promises';"
	if commonJs {
		line = "const { pipeline } = require('node:stream/promises');"
	}
	var existing []*ast.Node
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if commonJs {
			if isRequireStatement(sourceFile, stmt) {
				existing = append(existing, stmt)
			}
		} else if ast.IsImportDeclaration(stmt) {
			existing = append(existing, stmt)
		}
	}
	return fixkit.NewImportInsertion(sourceFile.Text(), sourceFile, existing, []string{line})
}

func pipelineFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	statement := fixkit.EnclosingStatement(input.Node)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	call := ast.SkipOuterExpressions(statement.AsExpressionStatement().Expression, ast.OEKAll)
	if !isPipeCall(call) || fixkit.Start(sourceFile, call) != fixkit.Start(sourceFile, input.Node) {
		return nil
	}
	owner := fixkit.Ancestor(tsx.Parent(statement), func(parent *ast.Node) bool {
		return ast.IsFunctionLike(parent) || ast.IsClassStaticBlockDeclaration(parent)
	})
	if owner == nil || !ast.IsFunctionLike(owner) || !isAsyncNonGenerator(owner) {
		return nil
	}
	chain := pipeChain(call)
	if len(chain) == 0 {
		return nil
	}
	// Each stream keeps its own text; a comment around them would be deleted.
	text := sourceFile.Text()
	keptEnd := fixkit.Start(sourceFile, statement)
	streams := make([]string, 0, len(chain))
	for _, stream := range chain {
		if ast.IsSpreadElement(stream) || ast.IsOptionalChain(stream) {
			return nil
		}
		if fixkit.HasCommentBetween(text, keptEnd, fixkit.Start(sourceFile, stream)) {
			return nil
		}
		keptEnd = stream.End()
		streams = append(streams, fixkit.TextOf(sourceFile, stream))
	}
	if fixkit.HasCommentBetween(text, keptEnd, statement.End()) {
		return nil
	}
	edits := []sitefix.Edit{{
		Start:   fixkit.Start(sourceFile, statement),
		End:     statement.End(),
		NewText: "await pipeline(" + strings.Join(streams, ", ") + ");",
	}}
	hasPipeline := false
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if importsPipeline(sourceFile, stmt) {
			hasPipeline = true
			break
		}
	}
	if !hasPipeline {
		if fixkit.NameTaken(sourceFile, "pipeline") {
			return nil
		}
		edits = append(edits, pipelineImport(sourceFile))
	}
	return &sitefix.Result{
		Edits:          edits,
		RequiresReview: true,
		Note:           pipelineNote,
		SeparateEdits:  true,
	}
}

func responseParameter(fn *ast.Node) *ast.Node {
	for _, parameter := range tsx.Parameters(fn) {
		if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == "res" {
			return parameter
		}
	}
	return nil
}

func numberGuardFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	text := sourceFile.Text()
	call := fixkit.Ancestor(input.Node, ast.IsCallExpression)
	if call == nil || fixkit.Start(sourceFile, call) != fixkit.Start(sourceFile, input.Node) {
		return nil
	}
	if !numberParsers.Has(fixkit.TextOf(sourceFile, call.Expression())) {
		return nil
	}
	declaration := tsx.Parent(call)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	declarationList := tsx.Parent(declaration)
	if declarationList == nil || !ast.IsVariableDeclarationList(declarationList) {
		return nil
	}
	statement := tsx.Parent(declarationList)
	if statement == nil || !ast.IsVariableStatement(statement) || len(declarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	block := tsx.Parent(statement)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	handler := tsx.Parent(block)
	if handler == nil || !ast.IsFunctionLike(handler) || responseParameter(handler) == nil {
		return nil
	}
	args := call.Arguments()
	if len(args) == 0 {
		return nil
	}
	arg := ast.SkipOuterExpressions(args[0], ast.OEKAll)
	isRequestField := arg != nil &&
		ast.IsPropertyAccessExpression(arg) &&
		ast.IsPropertyAccessExpression(arg.Expression()) &&
		requestMembers.Has(arg.Expression().Name().Text()) &&
		ast.IsIdentifier(arg.Expression().Expression())
	if !isRequestField {
		return nil
	}
	name := declaration.Name().Text()
	guard := "if (!Number.isFinite(" + name + ")) return res.status(400).json({ error: 'Invalid " + arg.Name().Text() + "' });"
	indentation := fixkit.IndentationAt(text, fixkit.Start(sourceFile, statement))
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: statement.End(), End: statement.End(), NewText: "\n" + indentation + guard}},
		RequiresReview: true,
		Note:           numberNote,
	}
}
