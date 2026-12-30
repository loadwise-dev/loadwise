package source

// Fixes async-route-unhandled-rejection and async-callback-unhandled-rejection.

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	defaultErrorIndentUnit = "  "
	guardedCallbackMessage = "The awaited helper handles rejections from the operation. Check the arguments, recovery code, and remaining callback work for a separate failure before adding a handler."
)

type logBindingsInfo struct {
	loggers    []*ast.Node
	errorCalls []*ast.Node
	evalScopes []*ast.Node
	consoles   []*ast.Node
}

func flaggedAsyncFunction(source *ast.SourceFile, node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	start := nodeStart(source, node)
	return fixkit.Ancestor(node, func(current *ast.Node) bool {
		return (ast.IsArrowFunction(current) || ast.IsFunctionExpression(current)) && nodeStart(source, current) == start
	})
}

func wrapBodyEdit(file *sitefix.File, fn *ast.Node, catchStatement string, tryLogger bool) *sitefix.Edit {
	source := file.Source
	body := fn.Body()
	if body == nil || !ast.IsBlock(body) {
		return nil
	}
	stmts := tsx.Statements(body)
	if len(stmts) == 0 {
		return nil
	}
	text := source.Text()
	if fixkit.HasMultilineTemplate(source, nodeStart(source, body), body.End()) {
		return nil
	}
	first := stmts[0]
	last := stmts[len(stmts)-1]
	openLine := sitefix.LineOf(file.LineStarts, nodeStart(source, body))
	closeLine := sitefix.LineOf(file.LineStarts, body.End()-1)
	if sitefix.LineOf(file.LineStarts, nodeStart(source, first)) == openLine ||
		sitefix.LineOf(file.LineStarts, last.End()) == closeLine {
		return nil
	}
	statementIndent := indentationAt(text, nodeStart(source, first))
	closeIndent := indentationAt(text, body.End()-1)
	unit := defaultErrorIndentUnit
	if strings.HasPrefix(statementIndent, closeIndent) {
		if rest := statementIndent[len(closeIndent):]; rest != "" {
			unit = rest
		}
	}
	start := lineStart(text, nodeStart(source, first))
	rawLines := strings.Split(strings.ReplaceAll(text[start:last.End()], "\r\n", "\n"), "\n")
	indented := make([]string, len(rawLines))
	for i, line := range rawLines {
		if jskit.Trim(line) != "" {
			indented[i] = unit + line
		} else {
			indented[i] = line
		}
	}
	catchLines := []string{catchStatement}
	if tryLogger {
		catchLines = []string{"try {", unit + "await logger.error(error);", "} catch {", unit + catchStatement, "}"}
	}
	wrapped := []string{statementIndent + "try {"}
	wrapped = append(wrapped, indented...)
	wrapped = append(wrapped, statementIndent+"} catch (error) {")
	for _, line := range catchLines {
		wrapped = append(wrapped, statementIndent+unit+line)
	}
	wrapped = append(wrapped, statementIndent+"}")
	return &sitefix.Edit{
		Start:   start,
		End:     last.End(),
		NewText: strings.Join(wrapped, eolOf(text)),
	}
}

func routeTryCatch(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	fn := flaggedAsyncFunction(source, input.Node)
	if fn == nil || len(tsx.Parameters(fn)) != 2 {
		return nil
	}
	for _, param := range tsx.Parameters(fn) {
		p := param.AsParameterDeclaration()
		if p.DotDotDotToken != nil || tsx.QuestionToken(param) != nil || p.Initializer != nil {
			return nil
		}
	}
	if fixkit.MentionsIdentifier(fn, "next") {
		return nil
	}
	wrap := wrapBodyEdit(input.File, fn, "next(error);", false)
	if wrap == nil {
		return nil
	}
	response := tsx.Parameters(fn)[1]
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			{Start: response.End(), End: response.End(), NewText: ", next"},
			*wrap,
		},
		Note: "Errors from the handler now reach the Express error middleware through next(error). Check that a response is not already sent before the error, and type `next` as NextFunction if the parameters are annotated.",
	}
}

func collectLogBindings(source *ast.SourceFile) logBindingsInfo {
	var result logBindingsInfo
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			callee := sharedmisc.UnwrapExpression(node.Expression())
			if callee != nil && ast.IsIdentifier(callee) && callee.Text() == "eval" && node.QuestionDotToken() == nil {
				scope := fixkit.Ancestor(node, ast.IsFunctionLike)
				if scope == nil {
					scope = source.AsNode()
				}
				result.evalScopes = append(result.evalScopes, scope)
			}
		}
		if ast.IsIdentifier(node) && (node.Text() == "console" || node.Text() == "globalThis" || node.Text() == "logger") {
			parent := tsx.Parent(node)
			isNamedDecl := parent != nil && (ast.IsEnumDeclaration(parent) || ast.IsModuleDeclaration(parent) || ast.IsImportEqualsDeclaration(parent)) && parent.Name() == node
			if bindsName(node) || isNamedDecl {
				if node.Text() != "logger" {
					result.consoles = append(result.consoles, node)
				} else {
					result.loggers = append(result.loggers, node)
				}
			} else if node.Text() == "logger" && parent != nil &&
				ast.IsPropertyAccessExpression(parent) && parent.Expression() == node &&
				propertyName(parent) == "error" && parent.QuestionDotToken() == nil {
				grandparent := tsx.Parent(parent)
				if grandparent != nil && ast.IsCallExpression(grandparent) &&
					grandparent.QuestionDotToken() == nil && grandparent.Expression() == parent {
					result.errorCalls = append(result.errorCalls, node)
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	return result
}

func nodeEncloses(scope *ast.Node, use *ast.Node) bool {
	return scope.Pos() <= use.Pos() && scope.End() >= use.End()
}

func couldBindIdentifier(use *ast.Node, id *ast.Node) bool {
	decl := tsx.Parent(id)
	for decl != nil && ast.IsBindingElement(decl) {
		decl = tsx.Parent(tsx.Parent(decl))
	}
	if decl == nil {
		return true
	}
	if ast.IsMethodDeclaration(decl) || ast.IsGetAccessorDeclaration(decl) || ast.IsSetAccessorDeclaration(decl) {
		return false
	}
	if ast.IsParameterDeclaration(decl) {
		return nodeEncloses(tsx.Parent(decl), use)
	}
	if ast.IsFunctionExpression(decl) || ast.IsClassExpression(decl) {
		return nodeEncloses(decl, use)
	}
	declParent := tsx.Parent(decl)
	if ast.IsVariableDeclaration(decl) && declParent != nil && ast.IsCatchClause(declParent) {
		return nodeEncloses(declParent, use)
	}
	lexical := !ast.IsVariableDeclaration(decl) || (declParent != nil && (declParent.Flags&ast.NodeFlagsBlockScoped) != 0)
	owner := fixkit.Ancestor(declParent, func(scope *ast.Node) bool {
		return ast.IsFunctionLike(scope) || ast.IsSourceFile(scope) || ast.IsModuleBlock(scope) ||
			(lexical && (ast.IsBlock(scope) || ast.IsCaseBlock(scope) || ast.IsIterationStatement(scope, false)))
	})
	return owner == nil || nodeEncloses(owner, use)
}

func hasModuleLogger(source *ast.SourceFile, fn *ast.Node, bindings logBindingsInfo) bool {
	var visible []*ast.Node
	for _, id := range bindings.loggers {
		if couldBindIdentifier(fn, id) {
			visible = append(visible, id)
		}
	}
	if len(visible) != 1 {
		return false
	}
	binding := tsx.Parent(visible[0])
	if ast.IsVariableDeclaration(binding) {
		declList := tsx.Parent(binding)
		varStmt := tsx.Parent(declList)
		owner := tsx.Parent(varStmt)
		if declList == nil || (declList.Flags&ast.NodeFlagsConst) == 0 || owner == nil || !ast.IsSourceFile(owner) {
			return false
		}
		if binding.End() >= nodeStart(source, fn) {
			return false
		}
		if init := binding.Initializer(); init != nil {
			return ast.IsIdentifier(init) && init.Text() == "console"
		}
		declared := tsx.DeclaredType(binding)
		return declared != nil && declared.Kind == ast.KindAnyKeyword
	}
	hasSafeErrorCall := false
	for _, call := range bindings.errorCalls {
		if fixkit.Ancestor(call, ast.IsWithStatement) != nil {
			continue
		}
		shadowed := false
		for _, id := range bindings.loggers {
			if id != visible[0] && couldBindIdentifier(call, id) {
				shadowed = true
				break
			}
		}
		if !shadowed {
			hasSafeErrorCall = true
			break
		}
	}
	if !hasSafeErrorCall {
		return false
	}
	if ast.IsImportClause(binding) {
		return !binding.AsImportClause().IsTypeOnly()
	}
	if ast.IsNamespaceImport(binding) {
		parent := tsx.Parent(binding)
		return parent != nil && ast.IsImportClause(parent) && !parent.AsImportClause().IsTypeOnly()
	}
	if ast.IsImportSpecifier(binding) {
		spec := binding.AsImportSpecifier()
		namedImports := tsx.Parent(binding)
		clause := tsx.Parent(namedImports)
		return !spec.IsTypeOnly && clause != nil && ast.IsImportClause(clause) && !clause.AsImportClause().IsTypeOnly()
	}
	return false
}

// A catch around the body cannot intercept a rejection from a promise returned without awaiting it.
func callbackCanBeWrapped(statements []*ast.Node) bool {
	lastHasAwait := false
	var mayReturnPromise func(*ast.Node) bool
	mayReturnPromise = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			value := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
			if !ast.IsLiteralExpression(value) && !ast.IsAwaitExpression(value) &&
				value.Kind != ast.KindTrueKeyword && value.Kind != ast.KindFalseKeyword &&
				value.Kind != ast.KindNullKeyword && value.Kind != ast.KindVoidExpression {
				return true
			}
		}
		if ast.IsAwaitExpression(node) || (ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil) {
			lastHasAwait = true
		}
		return tsx.ForEachChildUntil(node, mayReturnPromise)
	}
	for _, statement := range statements {
		lastHasAwait = false
		if mayReturnPromise(statement) {
			return false
		}
	}
	return lastHasAwait
}

func callbackTryCatch(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	message, _ := input.Finding.Get("message").(string)
	if message == guardedCallbackMessage {
		return nil
	}
	source := input.File.Source
	fn := flaggedAsyncFunction(source, input.Node)
	if fn == nil || !ast.IsBlock(fn.Body()) || fixkit.Ancestor(fn, ast.IsWithStatement) != nil {
		return nil
	}
	stmts := tsx.Statements(fn.Body())
	if !callbackCanBeWrapped(stmts) {
		return nil
	}
	bindings := collectLogBindings(source)
	for _, id := range bindings.consoles {
		if couldBindIdentifier(fn, id) {
			return nil
		}
	}
	for _, scope := range bindings.evalScopes {
		if nodeEncloses(scope, fn) {
			return nil
		}
	}
	wrap := wrapBodyEdit(input.File, fn, "globalThis.console.error(error);", hasModuleLogger(source, fn, bindings))
	if wrap == nil {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{*wrap},
		Note:  "A rejection inside the callback is now logged instead of becoming an unhandled rejection. Add any retry, cleanup or alerting the callback needs.",
	}
}

var (
	asyncRouteFix = fixkit.RequireReview(
		"The handler now forwards its errors to next(error), which changes how failed requests are answered.",
		routeTryCatch,
		nil,
	)
	asyncCallbackFix = fixkit.RequireReview(
		"The callback now catches and logs its errors, which changes what happens when it fails.",
		callbackTryCatch,
		nil,
	)
)
