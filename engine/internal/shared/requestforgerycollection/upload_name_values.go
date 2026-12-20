// Port of lib/security/request-forgery/upload-name-values.ts.
//
// upload-client-filename value shapes shared by the multer and the other upload checks: aliases,
// a constant suffix after the client's name, `path.basename(name)`, and callbacks declared apart
// from the call they are passed to.
package requestforgerycollection

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// pathSeparators are the characters of the TypeScript regex /[/\\]/.
const pathSeparators = `/\`

// hasSeparator is `separator.test(text)`.
func hasSeparator(text string) bool {
	return strings.ContainsAny(text, pathSeparators)
}

// AliasInitializer returns the value an identifier holds: a `const`, or a `let` its scope never reassigns; nil when undefined.
func AliasInitializer(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	list := declaration.Parent
	if !ast.IsVariableDeclarationList(list) {
		return nil
	}
	initializer := tsx.Unreparse(declaration.Initializer())
	if list.Flags&ast.NodeFlagsConst != 0 {
		return initializer
	}
	if list.Flags&ast.NodeFlagsLet == 0 || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	scope := tsx.FindAncestor(list, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	if scope != nil && !isReassigned(scope, symbol, typeChecker) {
		return initializer
	}
	return nil
}

// NameBeforeSuffix returns the client's name inside `${name}`, `${name}.txt` or `name + '.txt'`: a constant suffix without a
// separator leaves two uploads with the same name colliding; nil when undefined.
func NameBeforeSuffix(node *ast.Node) *ast.Node {
	if ast.IsTemplateExpression(node) {
		template := node.AsTemplateExpression()
		if template.Head.Text() != "" || len(template.TemplateSpans.Nodes) != 1 {
			return nil
		}
		span := template.TemplateSpans.Nodes[0].AsTemplateSpan()
		if hasSeparator(span.Literal.Text()) {
			return nil
		}
		return tsx.Unreparse(span.Expression)
	}
	if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken {
		return nil
	}
	binary := node.AsBinaryExpression()
	suffix := strip(tsx.Unreparse(binary.Right))
	if ast.IsStringLiteralLike(suffix) && !hasSeparator(suffix.Text()) {
		return tsx.Unreparse(binary.Left)
	}
	return nil
}

// BasenameArgument: `path.basename(name)` drops the directories but keeps the name the client chose; nil when undefined.
func BasenameArgument(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	library := context.LibraryCall(call)
	if library == nil || library.Module == nil || *library.Module != "path" {
		return nil
	}
	method := library.Method
	if method == nil {
		method = library.Exported
	}
	if method == nil || *method != "basename" {
		return nil
	}
	name := nodeAt(tsx.Arguments(call), 0)
	if name != nil && !ast.IsSpreadElement(name) {
		return name
	}
	return nil
}

// The name a callback is declared under: `function onFile() {}` or `const onFile = () => {}`.
func callbackName(callback *ast.Node) *ast.Node {
	if ast.IsFunctionDeclaration(callback) {
		return callback.Name()
	}
	value := callback
	for ast.IsParenthesizedExpression(tsx.Parent(value)) {
		value = tsx.Parent(value)
	}
	holder := tsx.Parent(value)
	if holder == nil || !ast.IsVariableDeclaration(holder) || tsx.Unreparse(holder.Initializer()) != value {
		return nil
	}
	if holder.Parent.Flags&ast.NodeFlagsConst == 0 || !ast.IsIdentifier(holder.Name()) {
		return nil
	}
	return holder.Name()
}

// CallbackUses are the places a callback is used: the callback itself when written inline, otherwise every reference
// to the name it is declared under.
func CallbackUses(callback *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	name := callbackName(callback)
	if name == nil {
		return []*ast.Node{callback}
	}
	return coresyntaxast.ReferencesOf(name, ast.GetSourceFileOfNode(callback).AsNode(), typeChecker)
}

// NamedCallback returns the function a callback argument or option value names: written inline, or a function declaration
// or `const` function it refers to; nil when undefined.
func NamedCallback(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	node := strip(value)
	if node == nil {
		return nil
	}
	if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) || ast.IsMethodDeclaration(node) {
		return node
	}
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(node) {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(node)
	} else if ast.IsIdentifier(node) {
		symbol = typeChecker.GetSymbolAtLocation(node)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.IsFunctionDeclaration(declaration) {
		return declaration
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	initializer := strip(tsx.Unreparse(declaration.Initializer()))
	if initializer != nil && (ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer)) {
		return initializer
	}
	return nil
}
