package secinput

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	cjsFileRe      = jsre.MustCompile(`\.c[tj]s$`, "i")
	jsFileRe       = jsre.MustCompile(`\.jsx?$`, "i")
	blankToEolRe   = jsre.MustCompile(`^[ \t]*(?:\r?\n|$)`, "")
	bomShebangRe   = jsre.MustCompile(`^\x{FEFF}?(?:#![^\n]*\n)?`, "")
	nextResponseRe = jsre.MustCompile(`(?:^|\.)(?:Next)?Response$`, "")
)

func isDeclarationName(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if parent == nil {
		return false
	}
	if ast.IsVariableDeclaration(parent) || ast.IsParameterDeclaration(parent) || ast.IsBindingElement(parent) ||
		ast.IsFunctionDeclaration(parent) || ast.IsClassDeclaration(parent) || ast.IsImportSpecifier(parent) ||
		ast.IsNamespaceImport(parent) || ast.IsImportClause(parent) {
		return parent.Name() == node
	}
	return false
}

func isExternalModuleFile(source *ast.SourceFile) bool {
	for _, stmt := range source.Statements.Nodes {
		if ast.IsImportDeclaration(stmt) || ast.IsExportDeclaration(stmt) || ast.IsExportAssignment(stmt) {
			return true
		}
		if ast.CanHaveModifiers(stmt) {
			if mods := stmt.Modifiers(); mods != nil {
				for _, m := range mods.Nodes {
					if m.Kind == ast.KindExportKeyword {
						return true
					}
				}
			}
		}
	}
	return false
}

func pathImportEdit(source *ast.SourceFile) (edit *sitefix.Edit, ok bool) {
	bindingCount := 0
	commonJS := cjsFileRe.Test(source.FileName())
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == "path" && isDeclarationName(node) {
			bindingCount++
		}
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "require" {
			commonJS = true
		}
		if ast.IsPropertyAccessExpression(node) && ast.IsIdentifier(node.Expression()) {
			root := node.Expression().Text()
			if root == "exports" || (root == "module" && node.Name().Text() == "exports") {
				commonJS = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	if commonJS {
		return nil, false
	}
	existing := false
	for _, stmt := range source.Statements.Nodes {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		id := stmt.AsImportDeclaration()
		if id.ImportClause == nil || id.ImportClause.AsImportClause().IsTypeOnly() || !ast.IsStringLiteral(id.ModuleSpecifier) {
			continue
		}
		spec := id.ModuleSpecifier.Text()
		if spec != "node:path" && spec != "path" {
			continue
		}
		clause := id.ImportClause.AsImportClause()
		if (clause.Name() != nil && clause.Name().Text() == "path") ||
			(clause.NamedBindings != nil && ast.IsNamespaceImport(clause.NamedBindings) && clause.NamedBindings.Name().Text() == "path") {
			existing = true
			break
		}
	}
	if existing {
		return nil, bindingCount == 1
	}
	if bindingCount > 0 || (jsFileRe.Test(source.FileName()) && !isExternalModuleFile(source)) {
		return nil, false
	}
	var imports []*ast.Node
	for _, stmt := range source.Statements.Nodes {
		if ast.IsImportDeclaration(stmt) {
			imports = append(imports, stmt)
		}
	}
	text := source.Text()
	if len(imports) > 0 {
		last := imports[len(imports)-1]
		if !blankToEolRe.Test(text[last.End():]) {
			return nil, false
		}
		return &sitefix.Edit{Start: last.End(), End: last.End(), NewText: "\nimport path from 'node:path';"}, true
	}
	var lastDirective *ast.Node
	for _, stmt := range source.Statements.Nodes {
		if !ast.IsExpressionStatement(stmt) || !ast.IsStringLiteralLike(stmt.Expression()) {
			break
		}
		lastDirective = stmt
	}
	if lastDirective != nil {
		if !blankToEolRe.Test(text[lastDirective.End():]) {
			return nil, false
		}
		return &sitefix.Edit{Start: lastDirective.End(), End: lastDirective.End(), NewText: "\nimport path from 'node:path';"}, true
	}
	start := 0
	if match := bomShebangRe.Exec(text); match != nil {
		start = match.End()
	}
	return &sitefix.Edit{Start: start, End: start, NewText: "import path from 'node:path';\n"}, true
}

func uploadClientFilenameFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	access := fixkit.Ancestor(input.Node, ast.IsPropertyAccessExpression)
	if access == nil || ast.IsOptionalChain(access) {
		return nil
	}
	name := access.Name().Text()
	if name != "originalname" && name != "originalFilename" {
		return nil
	}
	importEdit, ok := pathImportEdit(source)
	if !ok {
		return nil
	}
	basename := "path.win32.basename(filename).replace(/^\\.{0,2}$/, () => { throw new Error('Invalid filename'); })"
	checked := "((filename) => typeof filename === 'string' ? " + basename + " : filename)(" + fixkit.TextOf(source, access) + ")"
	edits := []sitefix.Edit{fixkit.ReplaceNode(source, access, checked)}
	if importEdit != nil {
		edits = append(edits, *importEdit)
	}
	return &sitefix.Result{
		Edits: edits,
		Note:  "Strips both path separator styles and rejects empty or dot names. Prefer a generated filename.",
	}
}

func openRedirectFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil || len(call.Arguments()) == 0 {
		return nil
	}
	if ast.IsPropertyAccessExpression(call.Expression()) && nextResponseRe.Test(fixkit.TextOf(source, call.Expression().Expression())) {
		return nil
	}
	args := call.Arguments()
	target := args[0]
	if len(args) >= 2 && ast.IsNumericLiteral(args[0]) {
		target = args[1]
	}
	if target == nil || ast.IsStringLiteralLike(target) {
		return nil
	}
	inner := ast.SkipOuterExpressions(target, ast.OEKAll)
	if !ast.IsIdentifier(inner) && !ast.IsPropertyAccessExpression(inner) && !ast.IsElementAccessExpression(inner) {
		return nil
	}
	expr := fixkit.TextOf(source, target)
	_ = jskit.Trim
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, target, "((target) => typeof target === 'string' && target.startsWith('/') && !target.startsWith('//') && !/[\\\\\\t\\r\\n]/.test(target) ? target : '/')("+expr+")")},
		Note:  "Restricts the redirect to a relative path starting with `/` (not `//`), falling back to `/`.",
	}
}

func pathTraversalFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil || len(call.Arguments()) == 0 {
		return nil
	}
	arg := call.Arguments()[0]
	if !ast.IsCallExpression(arg) || !ast.IsPropertyAccessExpression(arg.Expression()) {
		return nil
	}
	method := arg.Expression().Name().Text()
	if method != "join" && method != "resolve" {
		return nil
	}
	for _, a := range arg.Arguments() {
		if ast.IsSpreadElement(a) {
			return nil
		}
	}
	if len(arg.Arguments()) == 0 {
		return nil
	}
	base := arg.Arguments()[0]
	if base == nil || !ast.IsStringLiteralLike(base) || base.Text() == "" {
		return nil
	}
	var dynamic []*ast.Node
	for _, seg := range arg.Arguments()[1:] {
		if !ast.IsStringLiteralLike(seg) {
			dynamic = append(dynamic, seg)
		}
	}
	if len(dynamic) != 1 {
		return nil
	}
	segment := dynamic[0]
	importEdit, ok := pathImportEdit(source)
	if !ok {
		return nil
	}
	checked := "path.basename(" + fixkit.TextOf(source, segment) + ").replace(/^\\.{0,2}$/, () => { throw new Error('Invalid path segment'); })"
	edits := []sitefix.Edit{fixkit.ReplaceNode(source, segment, checked)}
	if importEdit != nil {
		edits = append(edits, *importEdit)
	}
	return &sitefix.Result{
		Edits: edits,
		Note:  "Uses the basename and throws for empty names, `.` and `..`. Verify that rejecting those inputs is appropriate.",
	}
}

var (
	uploadClientFilenameWrappedFix = fixkit.RequireReview(
		"Confirm that invalid upload names should throw.",
		uploadClientFilenameFix,
		nil,
	)
	openRedirectWrappedFix = fixkit.RequireReview(
		"Rejects external URLs in redirects; confirm cross-origin redirects are not intended.",
		openRedirectFix,
		nil,
	)
	pathTraversalWrappedFix = fixkit.RequireReview(
		"Flattens the one runtime path segment with `path.basename()`; confirm nested relative paths are not required.",
		pathTraversalFix,
		nil,
	)
)
