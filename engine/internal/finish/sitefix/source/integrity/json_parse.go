package integrity

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The JSON parse fix.

const (
	badRequestStatus   = 400
	invalidJSONMessage = "Invalid JSON"
)

var (
	answerBadRequestWrapped = fixkit.RequireReview(
		"The handler now answers 400 for malformed input instead of throwing, which changes the response clients see.",
		answerBadRequest,
		nil,
	)
	errorResponses = map[string]string{
		"res":      "json",
		"response": "json",
		"reply":    "send",
	}
)

func isPlainInput(node *ast.Node) bool {
	if ast.IsIdentifier(node) || node.Kind == ast.KindThisKeyword {
		return true
	}
	if ast.IsPropertyAccessExpression(node) {
		return isPlainInput(node.Expression())
	}
	if ast.IsElementAccessExpression(node) {
		ea := node.AsElementAccessExpression()
		return ast.IsStringLiteralLike(ea.ArgumentExpression) && isPlainInput(ea.Expression)
	}
	if ast.IsNonNullExpression(node) || ast.IsParenthesizedExpression(node) {
		return isPlainInput(tsx.Unreparse(node.Expression()))
	}
	return false
}

func returnsValue(handler *ast.Node, body *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found || (node != handler && ast.IsFunctionLike(node)) {
			return
		}
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return found
}

func declaresName(root *ast.Node, name string) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		isDecl := ast.IsVariableDeclaration(node) || ast.IsParameterDeclaration(node) || ast.IsBindingElement(node) ||
			ast.IsFunctionDeclaration(node) || ast.IsClassDeclaration(node)
		if isDecl && node.Name() != nil && fixkit.MentionsIdentifier(node.Name(), name) {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

func answerBadRequest(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	call := fixkit.Ancestor(node, ast.IsCallExpression)
	if call == nil {
		return nil
	}
	decl := tsx.Parent(call)
	if decl == nil || !ast.IsVariableDeclaration(decl) || decl.Initializer() != call || !ast.IsIdentifier(decl.Name()) {
		return nil
	}
	args := call.Arguments()
	if len(args) != 1 || !isPlainInput(args[0]) {
		return nil
	}
	list := tsx.Parent(decl)
	if list == nil || !ast.IsVariableDeclarationList(list) ||
		len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		list.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	stmt := tsx.Parent(list)
	if stmt == nil || !ast.IsVariableStatement(stmt) || (stmt.Modifiers() != nil && len(stmt.Modifiers().Nodes) > 0) {
		return nil
	}
	block := tsx.Parent(stmt)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	handler := fixkit.Ancestor(block, ast.IsFunctionLike)
	if handler == nil || tsx.DeclaredType(handler) != nil || !requestsources.IsRequestHandler(handler) || ast.IsMethodDeclaration(handler) {
		return nil
	}
	// Wrappers and export aliases can pass Next.js route context as the
	// second argument even when the handler itself isn't exported by name.
	if requestsources.HasNextRouteExport(source) {
		return nil
	}
	body := handler.Body()
	params := tsx.Parameters(handler)
	if body == nil || len(params) < 2 {
		return nil
	}
	responseName, ok := requestsources.ParameterName(params[1])
	if !ok || responseName == "" {
		return nil
	}
	sendMethod, ok := errorResponses[responseName]
	if !ok || declaresName(body, responseName) {
		return nil
	}
	lineBreak := eolOf(text)
	stmtStart := fixkit.Start(source, stmt)
	indent := fixkit.IndentationAt(text, stmtStart)
	replyCall := responseName + ".status(" + strconv.Itoa(badRequestStatus) + ")." + sendMethod + "({ error: '" + invalidJSONMessage + "' })"
	var exitLines []string
	if returnsValue(handler, body) {
		exitLines = []string{"  return " + replyCall + ";"}
	} else {
		exitLines = []string{"  " + replyCall + ";", "  return;"}
	}
	typeText := ""
	// The rewrite keeps the type and call verbatim, but rebuilds their surrounding declaration.
	prefixEnd := fixkit.Start(source, call)
	if declared := tsx.DeclaredType(decl); declared != nil {
		if fixkit.HasCommentBetween(text, declared.End(), prefixEnd) {
			return nil
		}
		prefixEnd = fixkit.Start(source, declared)
		typeText = ": " + fixkit.TextOf(source, declared)
	}
	if fixkit.HasCommentBetween(text, stmtStart, prefixEnd) || fixkit.HasCommentBetween(text, call.End(), stmt.End()) {
		return nil
	}
	lines := []string{
		"let " + decl.Name().Text() + typeText + ";",
		"try {",
		"  " + decl.Name().Text() + " = " + fixkit.TextOf(source, call) + ";",
		"} catch {",
	}
	lines = append(lines, exitLines...)
	lines = append(lines, "}")
	for i := 1; i < len(lines); i++ {
		lines[i] = indent + lines[i]
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   stmtStart,
			End:     stmt.End(),
			NewText: strings.Join(lines, lineBreak),
		}},
		Note: "The variable is now declared with let before the try. Check that a " + strconv.Itoa(badRequestStatus) + " with this body matches your API's error format.",
	}
}
