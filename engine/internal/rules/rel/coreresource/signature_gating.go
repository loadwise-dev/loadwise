// Port of lib/performance/async/signature-gating.ts.

// Whether the text a JSON.parse reads was checked against a signature or HMAC first, so a failed check stops
// every path to the parse.
package coreresource

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A call that verifies rather than computes a signature: `verifySignature`, `jwt.verify`, Stripe's
// `constructEvent`, `crypto.timingSafeEqual`, `isValidHmac`. `createHmac(...).update(text)`,
// `logSignature(text)` and `verifyCaptcha(...)` only compute, record or check something else.
var signatureVerifier = jsre.MustCompile(`^(?:verify|verify\w*(?:signature|hmac|webhook|signed)\w*|timingSafeEqual|constructEvent\w*|(?:validate|check)\w*(?:signature|hmac)\w*|is\w*(?:signature|hmac)\w*valid\w*|isValid\w*(?:signature|hmac)\w*)$`, "i")

func isPropertyNameOf(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	return (ast.IsPropertyAccessExpression(parent) && parent.Name() == identifier) ||
		(ast.IsPropertyAssignment(parent) && parent.Name() == identifier)
}

// The same binding, not merely the same name: `verifyCaptcha({ text: other })` names a property `text`.
func referencesBinding(root *ast.Node, target *ast.Node, typeChecker *checker.Checker) bool {
	targetSymbol := typeChecker.GetSymbolAtLocation(target)
	if targetSymbol == nil {
		return false
	}
	found := false
	perfmisc.ForEachInScope(root, func(candidate *ast.Node) {
		if found || !ast.IsIdentifier(candidate) || candidate.Text() != target.Text() || isPropertyNameOf(candidate) {
			return
		}
		var symbol *ast.Symbol
		if parent := tsx.Parent(candidate); ast.IsShorthandPropertyAssignment(parent) {
			symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			symbol = typeChecker.GetSymbolAtLocation(candidate)
		}
		found = symbol == targetSymbol
	})
	return found
}

func contains(outer *ast.Node, inner *ast.Node) bool {
	return inner.Pos() >= outer.Pos() && inner.End() <= outer.End()
}

func exitsAlways(statement *ast.Node) bool {
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
		return true
	}
	if !ast.IsBlock(statement) {
		return false
	}
	statements := tsx.Statements(statement)
	return len(statements) > 0 && exitsAlways(statements[len(statements)-1])
}

// A verifier whose result says pass or fail does nothing when that result is dropped: `verify(text);`
// as a statement only protects when the verifier throws, so a boolean return does not gate.
func returnsVerdict(call *ast.Node, typeChecker *checker.Checker) bool {
	callType := typeChecker.GetTypeAtLocation(call)
	settled := typeChecker.LoadwiseGetAwaitedType(callType)
	if settled == nil {
		settled = callType
	}
	return settled.Flags()&checker.TypeFlagsBooleanLike != 0
}

// The statement runs on every path to the parse: it sits directly in a block that also holds the parse,
// so `if (req.user) verify(text);` does not count.
func runsBefore(statement *ast.Node, parse *ast.Node) bool {
	return contains(tsx.Parent(statement), parse)
}

// verifiedBranchResult is the TS type `VerifiedBranch`; passing and failing are nil where the TS holds undefined.
type verifiedBranchResult struct {
	test    *ast.Node
	passing *ast.Node
	failing *ast.Node
}

// Which branch of an enclosing `if` or ternary runs only when the verifier passed. Walking up,
// `negated` means "this expression is false implies the verifier passed": `&&` keeps a positive
// operand's guarantee, `||` keeps a negated one's, and anything else breaks the chain. Nil where the TS returns
// undefined.
func verifiedBranch(outer *ast.Node) *verifiedBranchResult {
	negated := false
	for current := outer; ; current = tsx.Parent(current) {
		parent := tsx.Parent(current)
		if isConditionOf(current) {
			var whenTrue, whenFalse *ast.Node
			if ast.IsIfStatement(parent) {
				ifStatement := parent.AsIfStatement()
				whenTrue, whenFalse = ifStatement.ThenStatement, ifStatement.ElseStatement
			} else if ast.IsConditionalExpression(parent) {
				conditional := parent.AsConditionalExpression()
				whenTrue, whenFalse = conditional.WhenTrue, conditional.WhenFalse
			}
			if negated {
				return &verifiedBranchResult{test: parent, passing: whenFalse, failing: whenTrue}
			}
			return &verifiedBranchResult{test: parent, passing: whenTrue, failing: whenFalse}
		}
		if ast.IsParenthesizedExpression(parent) {
			continue
		}
		if ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
			negated = !negated
			continue
		}
		keeps := ast.KindAmpersandAmpersandToken
		if negated {
			keeps = ast.KindBarBarToken
		}
		if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == keeps {
			continue
		}
		return nil
	}
}

// `if (verify(text)) return JSON.parse(text);` or `if (!verify(text)) return null; ... JSON.parse(text)`.
func conditionGuards(outer *ast.Node, parse *ast.Node) bool {
	branch := verifiedBranch(outer)
	if branch == nil {
		return false
	}
	if branch.passing != nil && contains(branch.passing, parse) {
		return true
	}
	return ast.IsIfStatement(branch.test) && branch.failing != nil && exitsAlways(branch.failing) && runsBefore(branch.test, parse)
}

// A verifier only protects the parse when a failure stops every path to it: the call throws as its own
// statement (awaited or not), or its result decides an `if` or ternary whose passing side holds the parse.
func gatesExecution(call *ast.Node, parse *ast.Node, typeChecker *checker.Checker) bool {
	outer := call
	for ast.IsAwaitExpression(tsx.Parent(outer)) || ast.IsParenthesizedExpression(tsx.Parent(outer)) {
		outer = tsx.Parent(outer)
	}
	if ast.IsExpressionStatement(tsx.Parent(outer)) {
		return !returnsVerdict(call, typeChecker) && runsBefore(tsx.Parent(outer), parse)
	}
	if conditionGuards(outer, parse) {
		return true
	}
	// Stripe's `const event = constructEvent(...)` throws on a bad signature, so binding its result gates too.
	declaration := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(declaration) {
		return false
	}
	name, _ := coresyntaxast.CalleeName(call, nil)
	return strings.HasPrefix(name, "constructEvent") &&
		ast.IsVariableDeclarationList(tsx.Parent(declaration)) &&
		runsBefore(tsx.Parent(tsx.Parent(declaration)), parse)
}

func isConditionOf(node *ast.Node) bool {
	parent := tsx.Parent(node)
	return (ast.IsIfStatement(parent) && tsx.Unreparse(parent.AsIfStatement().Expression) == node) ||
		(ast.IsConditionalExpression(parent) && tsx.Unreparse(parent.AsConditionalExpression().Condition) == node)
}

// The text being parsed was passed to a signature or HMAC verifier earlier in the same function, and a
// failed verification stops every path to the parse.
func isSignatureCheckedBefore(node *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return false
	}
	text := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
	owner := coresyntaxast.EnclosingFunction(node)
	if !ast.IsIdentifier(text) || owner == nil {
		return false
	}
	checked := false
	perfmisc.ForEachInScope(owner, func(candidate *ast.Node) {
		if checked || !ast.IsCallExpression(candidate) || candidate.End() > node.Pos() {
			return
		}
		name, _ := coresyntaxast.CalleeName(candidate, nil)
		checked = signatureVerifier.Test(name) &&
			anyNode(tsx.Arguments(candidate), func(argument *ast.Node) bool {
				return referencesBinding(tsx.Unreparse(argument), text, typeChecker)
			}) &&
			gatesExecution(candidate, node, typeChecker)
	})
	return checked
}

// anyNode is `nodes.some(test)`.
func anyNode(nodes []*ast.Node, test func(node *ast.Node) bool) bool {
	for _, node := range nodes {
		if test(node) {
			return true
		}
	}
	return false
}
