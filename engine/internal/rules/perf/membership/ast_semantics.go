package membership

// TODO(H-perf-collections): shared with other ports of lib/shared/analysis/ast-semantics.ts.

import (
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// memberAccessResult is the `{ receiver, name }` object memberAccess returns.
type memberAccessResult struct {
	receiver *ast.Node
	name     string
}

// numericKey is numericKey: the property key a numeric literal stands for; `1_000`, `1e3` and `0x3e8` are all
// '1000'.
func numericKey(text string) string {
	number, err := strconv.ParseFloat(strings.ReplaceAll(text, "_", ""), 64)
	if err != nil && !math.IsInf(number, 0) {
		number = math.NaN()
	}
	return javaScriptNumberString(number)
}

// javaScriptNumberString is String(number) for a JavaScript number.
func javaScriptNumberString(number float64) string {
	switch {
	case math.IsNaN(number):
		return "NaN"
	case math.IsInf(number, 1):
		return "Infinity"
	case math.IsInf(number, -1):
		return "-Infinity"
	case number == 0:
		return "0"
	}
	magnitude := math.Abs(number)
	if magnitude >= 1e-6 && magnitude < 1e21 {
		return strconv.FormatFloat(number, 'f', -1, 64)
	}
	text := strconv.FormatFloat(number, 'e', -1, 64)
	mantissa, exponent, _ := strings.Cut(text, "e")
	sign := exponent[:1]
	exponent = strings.TrimLeft(exponent[1:], "0")
	return mantissa + "e" + sign + exponent
}

var bigIntDigits = regexp.MustCompile(`(?i)^(?:\d+|0x[\da-f]+|0o[0-7]+|0b[01]+)$`)
var decimalDigits = regexp.MustCompile(`^\d+$`)

// literalKey is literalKey; the second result is false where TypeScript returns undefined.
func literalKey(node *ast.Node) (string, bool) {
	switch {
	case ast.IsStringLiteralLike(node):
		return node.Text(), true
	case node.Kind == ast.KindNumericLiteral:
		return numericKey(node.Text()), true
	case node.Kind == ast.KindBigIntLiteral:
		digits := strings.TrimSuffix(strings.ReplaceAll(node.Text(), "_", ""), "n")
		// The AST can carry a partially typed literal in an editor buffer.
		if bigIntDigits.MatchString(digits) {
			return bigIntString(digits), true
		}
	case node.Kind == ast.KindPrefixUnaryExpression:
		return prefixLiteralKey(node)
	}
	return "", false
}

// bigIntString is String(BigInt(digits)) for digits the bigIntDigits pattern accepted.
func bigIntString(digits string) string {
	base := 0
	if decimalDigits.MatchString(digits) {
		base = 10
	}
	value, _ := new(big.Int).SetString(digits, base)
	return value.String()
}

// prefixLiteralKey is the PrefixUnaryExpression arm of literalKey.
func prefixLiteralKey(node *ast.Node) (string, bool) {
	prefix := node.AsPrefixUnaryExpression()
	operand := unwrapExpression(prefix.Operand)
	if operand.Kind == ast.KindNumericLiteral {
		if prefix.Operator == ast.KindPlusToken {
			return numericKey(operand.Text()), true
		}
		if prefix.Operator == ast.KindMinusToken {
			number, _ := strconv.ParseFloat(numericKey(operand.Text()), 64)
			return javaScriptNumberString(-number), true
		}
	}
	if prefix.Operator == ast.KindMinusToken && operand.Kind == ast.KindBigIntLiteral {
		key, ok := literalKey(operand)
		if !ok || key == "0" {
			return key, ok
		}
		return "-" + key, true
	}
	return "", false
}

// staticMemberName is staticMemberName: `b` for `a.b`, `a['b']`, `a[`b`]`; '0' for `a[0]`. False for `a.#b`,
// `a[key]` and other nodes.
func staticMemberName(expression *ast.Node) (string, bool) {
	if expression.Kind == ast.KindPropertyAccessExpression {
		if expression.Name().Kind == ast.KindIdentifier {
			return expression.Name().Text(), true
		}
		return "", false
	}
	if expression.Kind == ast.KindElementAccessExpression {
		return literalKey(unwrapExpression(expression.AsElementAccessExpression().ArgumentExpression))
	}
	return "", false
}

// memberAccess is memberAccess: `a.b` and `a['b']`, the receiver a member is read from, and its name.
func memberAccess(node *ast.Node) (memberAccessResult, bool) {
	if node.Kind != ast.KindPropertyAccessExpression && node.Kind != ast.KindElementAccessExpression {
		return memberAccessResult{}, false
	}
	name, ok := staticMemberName(node)
	if !ok {
		return memberAccessResult{}, false
	}
	return memberAccessResult{receiver: node.Expression(), name: name}, true
}

// isUnshadowedGlobal is isUnshadowedGlobal: a local `const process`, a parameter `window` or `import Number from
// ...` shadows the global. Lib globals and names the program never declares do not.
func isUnshadowedGlobal(context *rule.Context, node *ast.Node, name string) bool {
	if node.Kind != ast.KindIdentifier || node.Text() != name || isPropertyNamePosition(node) {
		return false
	}
	symbol := symbolOf(context, node)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
			return false
		}
	}
	return true
}

// referencesOf is referencesOf: every other identifier under `scope` that resolves to the same symbol as
// `identifier`, in source order.
func referencesOf(context *rule.Context, identifier *ast.Node, scope *ast.Node) []*ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(identifier)
	if symbol == nil {
		return nil
	}
	var references []*ast.Node
	for _, node := range identifiersByName(context, ast.GetSourceFileOfNode(scope))[identifier.Text()] {
		if node != identifier && node.Pos() >= scope.Pos() && node.End() <= scope.End() && referenceSymbol(context, node) == symbol {
			references = append(references, node)
		}
	}
	return references
}
