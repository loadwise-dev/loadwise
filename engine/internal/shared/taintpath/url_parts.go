package taintpath

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// StripExpression is the `stripExpression` of bindings.cjs: removes parentheses, assertions and `await`; nil in, nil out.
type StripExpression func(node *ast.Node) *ast.Node

// urlPiece is a template span or `+` operand: literal text, or an expression whose value is only known at run time.
// The TS union of LiteralPiece and DynamicPiece is told apart by `'text' in piece`: isText here.
type urlPiece struct {
	isText     bool
	text       string
	expression *ast.Node
}

// pathOnlyFields are the URL fields that never carry a host.
var pathOnlyFields = []string{"pathname", "search", "hash"}

// urlPartsMaxAliasDepth bounds the const aliases followed before giving up.
const urlPartsMaxAliasDepth = 4

func isPathOnlyField(name string) bool {
	for _, field := range pathOnlyFields {
		if field == name {
			return true
		}
	}
	return false
}

// literalText is the text of a string literal or of a const alias of one; ok is false for undefined.
func literalText(node *ast.Node, typeChecker *checker.Checker, strip StripExpression, depth int) (text string, ok bool) {
	value := strip(node)
	if value == nil || depth > urlPartsMaxAliasDepth {
		return "", false
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if ast.IsIdentifier(value) {
		declaration := constantDeclaration(value, typeChecker)
		if declaration == nil {
			return "", false
		}
		return literalText(declaration.Initializer(), typeChecker, strip, depth+1)
	}
	return "", false
}

// textOrExpression is `text === undefined ? { expression } : { text }`.
func textOrExpression(operand *ast.Node, typeChecker *checker.Checker, strip StripExpression) urlPiece {
	if text, ok := literalText(operand, typeChecker, strip, 0); ok {
		return urlPiece{isText: true, text: text}
	}
	return urlPiece{expression: operand}
}

// urlPieces are the template spans or `+` operands, left to right, as { text } or { expression }; ok is false for
// undefined.
func urlPieces(expression *ast.Node, typeChecker *checker.Checker, strip StripExpression) (pieces []urlPiece, ok bool) {
	if ast.IsTemplateExpression(expression) {
		template := expression.AsTemplateExpression()
		pieces = []urlPiece{{isText: true, text: template.Head.Text()}}
		for _, spanNode := range template.TemplateSpans.Nodes {
			span := spanNode.AsTemplateSpan()
			// `${API_ORIGIN}/files/${id}`: a constant string span is literal text, so it can fix the origin.
			pieces = append(pieces,
				textOrExpression(span.Expression, typeChecker, strip),
				urlPiece{isText: true, text: span.Literal.Text()})
		}
		return pieces, true
	}
	if isPlusExpression(expression) {
		var operands []*ast.Node
		left := expression
		for isPlusExpression(left) {
			operands = append(operands, left.AsBinaryExpression().Right)
			left = strip(left.AsBinaryExpression().Left)
		}
		pieces = make([]urlPiece, 0, len(operands)+1)
		pieces = append(pieces, textOrExpression(left, typeChecker, strip))
		for _, operand := range slices.Backward(operands) {
			pieces = append(pieces, textOrExpression(operand, typeChecker, strip))
		}
		return pieces, true
	}
	return nil, false
}

func isPlusExpression(node *ast.Node) bool {
	return ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken
}

func constantDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration != nil && ast.IsVariableDeclaration(declaration) && coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return declaration
	}
	return nil
}

func isAssignmentOperator(kind ast.Kind) bool {
	return kind >= ast.KindFirstAssignment && kind <= ast.KindLastAssignment
}

func singleBlockAssignment(declaration *ast.Node, usage *ast.Node, typeChecker *checker.Checker) *ast.Node {
	initializer := declaration.Initializer()
	if initializer == nil {
		return nil
	}
	if text, ok := stripEmpty(initializer); !ok || text != "" {
		return nil
	}
	block := tsx.FindAncestor(declaration, ast.IsBlock)
	if block == nil || usage.Pos() < declaration.End() || usage.End() > block.End() {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
	var assigned *ast.Node
	count := 0
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		// A compound write (`target += x`) also changes the value, so it rules out the shortcut.
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			if isAssignmentOperator(binary.OperatorToken.Kind) &&
				ast.IsIdentifier(binary.Left) &&
				node.End() < usage.Pos() &&
				typeChecker.GetSymbolAtLocation(binary.Left) == symbol {
				if binary.OperatorToken.Kind == ast.KindEqualsToken {
					assigned = binary.Right
				}
				count++
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(block)
	if count == 1 {
		return assigned
	}
	return nil
}

func stripEmpty(node *ast.Node) (text string, ok bool) {
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	return "", false
}

// leadingText is the text a list of pieces starts with, when it starts with literal text: adjacent literal pieces read
// as one string, as they would in the source. ok is false for undefined.
func leadingText(pieces []urlPiece, found bool) (text string, ok bool) {
	if !found {
		return "", false
	}
	for _, piece := range pieces {
		if !piece.isText {
			break
		}
		text += piece.text
		ok = true
	}
	return text, ok
}

// IsUrlConstructor is isUrlConstructor; name is "URL" or "URLSearchParams" (the TS default is "URL": pass it explicitly).
func IsUrlConstructor(callee *ast.Node, typeChecker *checker.Checker, name string) bool {
	if !ast.IsIdentifier(callee) {
		return false
	}
	imported := securitybindings.ImportedFrom(callee, typeChecker)
	if imported != nil {
		return imported.Module == "url" && imported.Exported != nil && *imported.Exported == name
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(callee); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return callee.Text() == name && (declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile)
}

func isAsyncOrGenerator(fn *ast.Node) bool {
	if modifiers := fn.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindAsyncKeyword {
				return true
			}
		}
	}
	return ast.IsFunctionExpression(fn) && fn.AsFunctionExpression().AsteriskToken != nil
}

// formatterPrefix: a direct call to a const formatter can prove the prefix despite dynamic substitutions in its return
// value. ok is false for undefined.
func formatterPrefix(node *ast.Node, typeChecker *checker.Checker, strip StripExpression, depth int) (prefix string, ok bool) {
	call := strip(node)
	if call == nil || depth > urlPartsMaxAliasDepth {
		return "", false
	}
	if ast.IsIdentifier(call) {
		declaration := constantDeclaration(call, typeChecker)
		if declaration == nil {
			return formatterPrefix(nil, typeChecker, strip, depth+1)
		}
		return formatterPrefix(declaration.Initializer(), typeChecker, strip, depth+1)
	}
	if !ast.IsCallExpression(call) {
		return "", false
	}
	callee := strip(call.Expression())
	if !ast.IsIdentifier(callee) || call.AsCallExpression().QuestionDotToken != nil {
		return "", false
	}
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return "", false
	}
	fn := strip(declaration.Initializer())
	if fn == nil || !(ast.IsArrowFunction(fn) || ast.IsFunctionExpression(fn)) {
		return "", false
	}
	if isAsyncOrGenerator(fn) {
		return "", false
	}
	var returned *ast.Node
	if body := fn.Body(); ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) {
			return "", false
		}
		returned = statements[0].Expression()
	} else {
		returned = body
	}
	value := strip(returned)
	if value == nil {
		return "", false
	}
	if text, found := literalText(value, typeChecker, strip, 0); found {
		return text, true
	}
	return leadingText(urlPieces(value, typeChecker, strip))
}

// CreateUrlControl is createUrlControl; trace is TaintApi['trace'].
func CreateUrlControl(typeChecker *checker.Checker, trace func(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace, strip StripExpression) func(expression *ast.Node) *model.UrlControl {
	tracedUrl := func(node *ast.Node) *model.Trace {
		return trace(node, model.SinkKindURL, nil)
	}

	var urlInstance func(node *ast.Node, depth int) bool
	urlInstance = func(node *ast.Node, depth int) bool {
		expression := strip(node)
		if expression == nil || depth > urlPartsMaxAliasDepth {
			return false
		}
		if ast.IsNewExpression(expression) {
			return IsUrlConstructor(strip(expression.Expression()), typeChecker, "URL")
		}
		if !ast.IsIdentifier(expression) {
			return false
		}
		declaration := constantDeclaration(expression, typeChecker)
		if declaration == nil {
			return urlInstance(nil, depth+1)
		}
		return urlInstance(declaration.Initializer(), depth+1)
	}

	var control func(node *ast.Node, depth int) *model.UrlControl

	piecesControl := func(pieces []urlPiece, depth int) *model.UrlControl {
		prefix := ""
		// Literal text after the last clean runtime piece, or nil while every piece so far is literal.
		var textAfterBase *string
		// Once a fixed origin or leading path separator has been crossed, subsequent clean path segments cannot un-fix
		// the origin.
		pastOrigin := false
		for _, piece := range pieces {
			if piece.isText {
				if textAfterBase == nil {
					prefix += piece.text
				} else {
					appended := *textAfterBase + piece.text
					textAfterBase = &appended
				}
				if appendedUrlPart(prefix, textAfterBase) == appendedUrlPartPath {
					pastOrigin = true
				}
				continue
			}
			traced := tracedUrl(piece.expression)
			if traced == nil {
				if prefix == "" && textAfterBase == nil {
					prefix, _ = formatterPrefix(piece.expression, typeChecker, strip, 0)
				}
				if appendedUrlPart(prefix, textAfterBase) == appendedUrlPartPath {
					pastOrigin = true
				}
				empty := ""
				textAfterBase = &empty
				continue
			}
			// A traced first piece can itself be a whole URL.
			if prefix == "" && textAfterBase == nil {
				return control(piece.expression, depth+1)
			}
			part := appendedUrlPart(prefix, textAfterBase)
			if pastOrigin {
				part = appendedUrlPartPath
			}
			return &model.UrlControl{Part: string(part), Trace: *traced}
		}
		return nil
	}

	aliasTarget := func(expression *ast.Node) *ast.Node {
		if declaration := constantDeclaration(expression, typeChecker); declaration != nil {
			return declaration.Initializer()
		}
		symbol := typeChecker.GetSymbolAtLocation(expression)
		if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
			return nil
		}
		return singleBlockAssignment(symbol.ValueDeclaration, expression, typeChecker)
	}

	// `new URL(input, base)`: an absolute input replaces the base, so input decides the host unless it starts as a path.
	newUrlControl := func(expression *ast.Node, depth int) *model.UrlControl {
		arguments := callArguments(expression)
		if len(arguments) == 0 {
			return nil
		}
		input := arguments[0]
		fromInput := control(input, depth+1)
		initialText, found := literalText(input, typeChecker, strip, 0)
		if !found {
			initialText, found = leadingText(urlPieces(strip(input), typeChecker, strip))
		}
		if fromInput != nil && (fromInput.Part != string(appendedUrlPartPath) || fromInput.RawPathname) {
			return fromInput
		}
		if found && initialText != "" && startsWithFixedOrigin(initialText) {
			return fromInput
		}
		if len(arguments) > 1 {
			if fromBase := control(arguments[1], depth+1); fromBase != nil {
				return fromBase
			}
		}
		return fromInput
	}

	control = func(node *ast.Node, depth int) *model.UrlControl {
		expression := strip(node)
		if expression == nil {
			return nil
		}
		if depth > urlPartsMaxAliasDepth {
			if traced := tracedUrl(expression); traced != nil {
				return &model.UrlControl{Part: string(appendedUrlPartWhole), Trace: *traced}
			}
			return nil
		}
		if ast.IsIdentifier(expression) {
			// A guard on the alias (`if (!ALLOWED.includes(next)) return`) cleans it even though its initializer is
			// not.
			if tracedUrl(expression) == nil {
				return nil
			}
			if target := aliasTarget(expression); target != nil {
				return control(target, depth+1)
			}
		}
		if ast.IsPropertyAccessExpression(expression) && urlInstance(expression.Expression(), depth+1) {
			name := expression.Name().Text()
			if isPathOnlyField(name) {
				traced := tracedUrl(expression)
				if traced == nil {
					return nil
				}
				return &model.UrlControl{Part: string(appendedUrlPartPath), Trace: *traced, RawPathname: name == "pathname"}
			}
			if name == "href" {
				return control(expression.Expression(), depth+1)
			}
		}
		if ast.IsCallExpression(expression) &&
			ast.IsPropertyAccessExpression(expression.Expression()) &&
			expression.Expression().Name().Text() == "toString" &&
			urlInstance(expression.Expression().Expression(), depth+1) {
			return control(expression.Expression().Expression(), depth+1)
		}
		if ast.IsNewExpression(expression) && IsUrlConstructor(strip(expression.Expression()), typeChecker, "URL") {
			return newUrlControl(expression, depth)
		}
		if pieces, found := urlPieces(expression, typeChecker, strip); found {
			return piecesControl(pieces, depth)
		}
		traced := tracedUrl(expression)
		if traced == nil {
			return nil
		}
		part := appendedUrlPartWhole
		if ast.IsCallExpression(expression) {
			if prefix, found := formatterPrefix(expression, typeChecker, strip, 0); found && prefix != "" {
				part = appendedUrlPart(prefix, nil)
			}
		}
		return &model.UrlControl{Part: string(part), Trace: *traced}
	}

	return func(expression *ast.Node) *model.UrlControl {
		return control(expression, 0)
	}
}
