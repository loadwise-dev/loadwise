// Port of lib/security/injection/shell-output-guard.ts.
package filesinjection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

const maxAliases = 4

var fixedOutputPrefix = jsre.MustCompile(`^(?:echo|printf) +$`, "")

// Check a finite set of alphabetic tokens with no flags. The application regex never runs here.
var finiteTokenPattern = jsre.MustCompile(`^\/\^(?:[A-Za-z]+|\((?:\?:)?[A-Za-z]+(?:\|[A-Za-z]+)*\))\$\/$`, "")

func stringConversion(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsCallExpression(expression) || expression.AsCallExpression().QuestionDotToken != nil || len(astkit.Arguments(expression)) != 1 {
		return nil
	}
	if !coresyntaxast.IsUnshadowedGlobal(skipOuterExpressions(expressionOf(expression)), "String", typeChecker) {
		return nil
	}
	argument := astkit.Arguments(expression)[0]
	if !ast.IsSpreadElement(argument) {
		return argument
	}
	return nil
}

// methodCallShape is the `{ receiver, argument }` methodCall returns.
type methodCallShape struct {
	receiver *ast.Node
	argument *ast.Node
}

func methodCall(expression *ast.Node, name string) *methodCallShape {
	if !ast.IsCallExpression(expression) || expression.AsCallExpression().QuestionDotToken != nil || len(astkit.Arguments(expression)) != 1 {
		return nil
	}
	method := skipOuterExpressions(expressionOf(expression))
	if ast.IsPropertyAccessExpression(method) && method.AsPropertyAccessExpression().QuestionDotToken == nil && method.Name().Text() == name {
		return &methodCallShape{
			receiver: skipOuterExpressions(expressionOf(method)),
			argument: skipOuterExpressions(astkit.Arguments(expression)[0]),
		}
	}
	return nil
}

func stringSplit(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	split := methodCall(expression, "split")
	if split != nil && stringConversion(split.receiver, typeChecker) != nil {
		return split.argument
	}
	return nil
}

func firstSplitSource(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return nil
	}
	element := symbol.ValueDeclaration
	if element == nil || !ast.IsBindingElement(element) || initializerOfDeclaration(element) != nil || element.AsBindingElement().DotDotDotToken != nil {
		return nil
	}
	pattern := parentOf(element)
	if !ast.IsArrayBindingPattern(pattern) || at(pattern.Elements(), 0) != element {
		return nil
	}
	declaration := parentOf(pattern)
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.HasBitFlag(parentOf(declaration).Flags, ast.NodeFlagsConst) || initializerOfDeclaration(declaration) == nil {
		return nil
	}
	source := skipOuterExpressions(initializerOfDeclaration(declaration))
	separator := stringSplit(source, typeChecker)
	if separator != nil && ast.IsStringLiteralLike(separator) && separator.Text() != "" {
		return source
	}
	return nil
}

func joinedSplit(expression *ast.Node, typeChecker *checker.Checker) bool {
	join := methodCall(expression, "join")
	if join == nil || !ast.IsStringLiteralLike(join.argument) {
		return false
	}
	separator := stringSplit(join.receiver, typeChecker)
	return separator != nil && (ast.IsStringLiteralLike(separator) || ast.IsRegularExpressionLiteral(separator))
}

func primitiveStringOrigin(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(expression)
	for step := 0; step < maxAliases && ast.IsIdentifier(value); step++ {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		if initializer == nil {
			return firstSplitSource(value, typeChecker)
		}
		value = initializer
	}
	if ast.IsStringLiteralLike(value) ||
		ast.IsTemplateExpression(value) ||
		stringConversion(value, typeChecker) != nil ||
		joinedSplit(value, typeChecker) {
		return value
	}
	return nil
}

func outputToken(expression *ast.Node) *ast.Node {
	value := skipOuterExpressions(expression)
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := value.AsBinaryExpression()
		prefix := skipOuterExpressions(binary.Left)
		if ast.IsStringLiteralLike(prefix) && fixedOutputPrefix.Test(prefix.Text()) {
			return unreparse(binary.Right)
		}
	}
	if !ast.IsTemplateExpression(value) {
		return nil
	}
	template := value.AsTemplateExpression()
	if !fixedOutputPrefix.Test(template.Head.Text()) || len(template.TemplateSpans.Nodes) != 1 {
		return nil
	}
	token := template.TemplateSpans.Nodes[0].AsTemplateSpan()
	if token.Literal.Text() == "" {
		return unreparse(token.Expression)
	}
	return nil
}

// isGuardedOutputToken is isGuardedOutputToken of shell-output-guard.ts (exported there; used by command.ts).
func isGuardedOutputToken(expression *ast.Node, use *ast.Node, typeChecker *checker.Checker) bool {
	token := outputToken(expression)
	var origin *ast.Node
	if token != nil {
		origin = primitiveStringOrigin(token, typeChecker)
	}
	if origin == nil {
		return false
	}
	return taintpath.IsGuardedByCondition(use, func(condition *ast.Node, truth bool) bool {
		if !truth {
			return false
		}
		test := methodCall(condition, "test")
		if test == nil || !ast.IsRegularExpressionLiteral(test.receiver) || !finiteTokenPattern.Test(test.receiver.Text()) {
			return false
		}
		subject := stringConversion(test.argument, typeChecker)
		if subject == nil {
			subject = test.argument
		}
		return primitiveStringOrigin(subject, typeChecker) == origin
	})
}
