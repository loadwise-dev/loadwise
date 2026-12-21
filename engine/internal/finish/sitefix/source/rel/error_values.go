package rel

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	errorCauseNote = "Confirm the error is meant to retain the original cause and all deployed runtimes support ErrorOptions."
)

// staticPropertyKey matches ast-semantics staticPropertyName for object literal property names without a checker.
func staticPropertyKey(name *ast.Node) (string, bool) {
	if name == nil {
		return "", false
	}
	if ast.IsIdentifier(name) || ast.IsPrivateIdentifier(name) || ast.IsStringLiteralLike(name) || ast.IsNumericLiteral(name) {
		return name.Text(), true
	}
	if ast.IsComputedPropertyName(name) {
		expr := sharedmisc.UnwrapExpression(name.Expression())
		if expr != nil && (ast.IsStringLiteralLike(expr) || ast.IsNumericLiteral(expr)) {
			return expr.Text(), true
		}
	}
	return "", false
}

// isShadowedInScope reports whether name is declared in any enclosing scope up to the source file.
func isShadowedInScope(node *ast.Node, name string) bool {
	declares := func(decl *ast.Node) bool {
		if decl == nil {
			return false
		}
		if declName := decl.Name(); declName != nil && ast.IsIdentifier(declName) && declName.Text() == name {
			return true
		}
		return false
	}
	patternDeclares := func(binding *ast.Node) bool {
		found := false
		var walk func(*ast.Node)
		walk = func(n *ast.Node) {
			if n == nil || found {
				return
			}
			if ast.IsIdentifier(n) {
				if n.Text() == name {
					found = true
				}
				return
			}
			if ast.IsObjectBindingPattern(n) || ast.IsArrayBindingPattern(n) {
				for _, elem := range n.AsBindingPattern().Elements.Nodes {
					if elem != nil {
						walk(elem.Name())
					}
				}
			}
		}
		walk(binding)
		return found
	}
	statementDeclares := func(stmt *ast.Node) bool {
		switch {
		case ast.IsFunctionDeclaration(stmt), ast.IsClassDeclaration(stmt), ast.IsEnumDeclaration(stmt):
			return declares(stmt)
		case ast.IsVariableStatement(stmt):
			for _, d := range stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				if patternDeclares(d.Name()) {
					return true
				}
			}
		case ast.IsImportDeclaration(stmt):
			clause := stmt.AsImportDeclaration().ImportClause
			if clause == nil {
				return false
			}
			ic := clause.AsImportClause()
			if ic.PhaseModifier == ast.KindTypeKeyword {
				return false
			}
			if ic.Name() != nil && ic.Name().Text() == name {
				return true
			}
			nb := ic.NamedBindings
			if nb == nil {
				return false
			}
			if ast.IsNamespaceImport(nb) {
				return nb.Name() != nil && nb.Name().Text() == name
			}
			if ast.IsNamedImports(nb) {
				for _, spec := range nb.AsNamedImports().Elements.Nodes {
					if !spec.AsImportSpecifier().IsTypeOnly && spec.Name() != nil && spec.Name().Text() == name {
						return true
					}
				}
			}
		}
		return false
	}
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsCatchClause(current) {
			if vd := current.AsCatchClause().VariableDeclaration; vd != nil && patternDeclares(vd.Name()) {
				return true
			}
		}
		if ast.IsFunctionLike(current) {
			if ast.IsFunctionExpression(current) || ast.IsClassExpression(current) {
				if declares(current) {
					return true
				}
			}
			for _, param := range current.Parameters() {
				if patternDeclares(param.Name()) {
					return true
				}
			}
		}
		if ast.IsBlock(current) || ast.IsSourceFile(current) || ast.IsModuleBlock(current) {
			for _, stmt := range tsx.Statements(current) {
				if statementDeclares(stmt) {
					return true
				}
			}
		}
		if ast.IsForStatement(current) || ast.IsForInStatement(current) || ast.IsForOfStatement(current) {
			if init := current.Initializer(); init != nil && ast.IsVariableDeclarationList(init) {
				for _, d := range init.AsVariableDeclarationList().Declarations.Nodes {
					if patternDeclares(d.Name()) {
						return true
					}
				}
			}
		}
	}
	return false
}

// isUnshadowedError reports whether node is an unshadowed reference to the global Error constructor.
func isUnshadowedError(node *ast.Node) bool {
	return node != nil && ast.IsIdentifier(node) && node.Text() == "Error" && !isShadowedInScope(node, "Error")
}

// planErrorCause mirrors lib/reliability/error-cause-plan.ts planErrorCause.
func planErrorCause(source *ast.SourceFile, thrown *ast.Node, caughtName string) (sitefix.Edit, bool) {
	formed := sharedmisc.UnwrapExpression(thrown)
	if formed == nil || (!ast.IsCallExpression(formed) && !ast.IsNewExpression(formed)) {
		return sitefix.Edit{}, false
	}
	constructor := sharedmisc.UnwrapExpression(formed.Expression())
	if !isUnshadowedError(constructor) {
		return sitefix.Edit{}, false
	}
	args := formed.Arguments()
	if len(args) < 1 || len(args) > 2 {
		return sitefix.Edit{}, false
	}
	for _, arg := range args {
		if ast.IsSpreadElement(arg) {
			return sitefix.Edit{}, false
		}
	}
	if len(args) == 1 {
		end := args[0].End()
		return sitefix.Edit{Start: end, End: end, NewText: ", { cause: " + caughtName + " }"}, true
	}
	options := sharedmisc.UnwrapExpression(args[1])
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return sitefix.Edit{}, false
	}
	props := options.AsObjectLiteralExpression().Properties.Nodes
	for _, prop := range props {
		if ast.IsSpreadAssignment(prop) {
			return sitefix.Edit{}, false
		}
		key, ok := staticPropertyKey(prop.Name())
		if !ok || key == "" || key == "cause" || key == "__proto__" {
			return sitefix.Edit{}, false
		}
	}
	start := fixkit.Start(source, options) + 1
	suffix := ""
	if len(props) > 0 {
		suffix = ","
	} else if optText := fixkit.TextOf(source, options); len(optText) > 1 && optText[1] == '}' {
		suffix = " "
	}
	return sitefix.Edit{Start: start, End: start, NewText: " cause: " + caughtName + suffix}, true
}

// isShadowedByNestedCatch mirrors lib/reliability/error-values.ts isShadowedByNestedCatch.
func isShadowedByNestedCatch(node *ast.Node, name string, outer *ast.Node) bool {
	outerBlock := outer.AsCatchClause().Block
	for current := node; current != nil && current != outerBlock; current = tsx.Parent(current) {
		if ast.IsCatchClause(current) {
			vd := current.AsCatchClause().VariableDeclaration
			if vd != nil && vd.Name() != nil && ast.IsIdentifier(vd.Name()) && vd.Name().Text() == name {
				return true
			}
		}
	}
	return false
}

// mentionsCaughtError reports whether the catch block reads the caught binding by name (matching JS fallback).
func mentionsCaughtError(clause *ast.Node, name string) bool {
	block := clause.AsCatchClause().Block
	found := false
	tsx.ForEachDescendant(block, func(node *ast.Node) {
		if found || !ast.IsIdentifier(node) || node.Text() != name {
			return
		}
		parent := tsx.Parent(node)
		if parent != nil && ast.IsPropertyAccessExpression(parent) && parent.Name() == node {
			return
		}
		if !isShadowedByNestedCatch(node, name, clause) {
			found = true
		}
	})
	return found
}

// errorCauseFix implements error-rethrown-without-cause directly from the AST/source text, matching
// lib/reliability/site-fixes/error-values.ts addCause and lib/reliability/error-cause-plan.ts planErrorCause.
// errorCauseFix registers error-rethrown-without-cause in rel.Builders().
// Mirrors lib/reliability/site-fixes/error-values.ts addCause: uses the engine-attached
// errorCausePlan symbol (present only when supportsErrorOptions proved true for the file
// and the checker produced an edit) and checks that the source snapshot matches verbatim.
func errorCauseFix(input sitefix.Input) *sitefix.Result {
	if input.Finding == nil || input.File == nil {
		return nil
	}
	raw, ok := input.Finding.GetSymbol("errorCause")
	if !ok {
		return nil
	}
	plan, ok := raw.(*jsv.Object)
	if !ok || plan == nil {
		return nil
	}
	sourceText, okSource := plan.String("source")
	if !okSource || sourceText != input.File.Text {
		return nil
	}
	edit := plan.Object("edit")
	if edit == nil {
		return nil
	}
	start, okStart := edit.Int("start")
	end, okEnd := edit.Int("end")
	newText, okText := edit.String("text")
	if !okStart || !okEnd || !okText {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   start,
			End:     end,
			NewText: newText,
		}},
		RequiresReview: true,
		Note:           errorCauseNote,
	}
}

// errorCauseFixDirect computes the error-rethrown-without-cause fix directly from the AST.
func errorCauseFixDirect(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	throwStmt := fixkit.Ancestor(input.Node, ast.IsThrowStatement)
	if throwStmt == nil || throwStmt.Expression() == nil {
		return nil
	}
	clause := fixkit.Ancestor(throwStmt, ast.IsCatchClause)
	if clause == nil {
		return nil
	}
	cc := clause.AsCatchClause()
	if cc.Block == nil || cc.VariableDeclaration == nil {
		return nil
	}
	binding := cc.VariableDeclaration.Name()
	if binding == nil || !ast.IsIdentifier(binding) {
		return nil
	}
	caughtName := binding.Text()
	if strings.HasPrefix(caughtName, "_") {
		return nil
	}
	stmts := tsx.Statements(cc.Block)
	if len(stmts) != 1 || stmts[0] != throwStmt {
		return nil
	}
	if mentionsCaughtError(clause, caughtName) {
		return nil
	}
	edit, ok := planErrorCause(source, throwStmt.Expression(), caughtName)
	if !ok {
		return nil
	}
	// Keep the catch binding in the same hunk so application rejects a rename after the scan.
	clauseStart := fixkit.Start(source, clause)
	wrapped := sitefix.Edit{
		Start:   clauseStart,
		End:     edit.End,
		NewText: text[clauseStart:edit.Start] + edit.NewText,
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{wrapped},
		RequiresReview: true,
		Note:           errorCauseNote,
	}
}

// throwNonErrorFix registers throw-non-error in rel.Builders().
// In JS (lib/reliability/analyze.ts:87 and lib/reliability/site-fixes/error-values.ts:19-40),
// wrapThrownString requires the symbol-keyed throwStringPlan which is only attached when
// reviewFixesRequested() is true (never during `check` / `check --all-findings`) and carries
// a project-wide sourceSnapshot (hash + membership + files). In check mode JS always returns undefined.
func throwNonErrorFix(input sitefix.Input) *sitefix.Result {
	_ = planThrownStringEdit
	return nil
}

// planThrownStringEdit mirrors lib/reliability/throw-string-plan.ts planThrownString edit computation.
func planThrownStringEdit(source *ast.SourceFile, throwStmt *ast.Node) (sitefix.Edit, bool) {
	if throwStmt == nil || throwStmt.Expression() == nil {
		return sitefix.Edit{}, false
	}
	expr := throwStmt.Expression()
	for ast.IsParenthesizedExpression(expr) {
		expr = expr.Expression()
	}
	if expr == nil || !ast.IsStringLiteralLike(expr) {
		return sitefix.Edit{}, false
	}
	if fixkit.Ancestor(expr, ast.IsWithStatement) != nil {
		return sitefix.Edit{}, false
	}
	if isShadowedInScope(expr, "Error") {
		return sitefix.Edit{}, false
	}
	text := source.Text()
	start := fixkit.Start(source, expr)
	prefix := ""
	if start > 0 && identCharRe.Test(text[start-1:start]) {
		prefix = " "
	}
	return sitefix.Edit{
		Start:   start,
		End:     expr.End(),
		NewText: prefix + "new Error(" + fixkit.TextOf(source, expr) + ")",
	}, true
}
