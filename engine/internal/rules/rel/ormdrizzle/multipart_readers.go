// Port of lib/performance/request/multipart-readers.ts.

// upload-without-size-limit for body readers that buffer a whole multipart request and take no
// size option: h3 `readMultipartFormData(event)`, imported by name or through `import * as h3`.
package ormdrizzle

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const h3Module = "h3"
const h3Reader = "readMultipartFormData"

// h3 2.x: throws 413 when the declared or streamed body is larger than the limit.
const h3SizeAssertion = "assertBodySize"
const contentLength = "content-length"
const maxValueHops = 5

// h3Export is the h3 export a callee names: `readMultipartFormData` imported by name, or `h3.readMultipartFormData`.
// The second result is false where TypeScript returns undefined.
func h3Export(callee *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if ast.IsIdentifier(callee) {
		binding := coresyntaxast.ResolveImportedBinding(callee, typeChecker, nil)
		if binding != nil && binding.Module == h3Module && binding.Exported != nil {
			return *binding.Exported, true
		}
		return "", false
	}
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return "", false
	}
	binding := coresyntaxast.ResolveImportedBinding(sharedmisc.UnwrapExpression(callee.Expression()), typeChecker, nil)
	if binding != nil && binding.Module == h3Module && binding.Exported != nil && *binding.Exported == "*" {
		return coresyntaxast.StaticMemberName(callee)
	}
	return "", false
}

// readsContentLength resolves a short local chain, including const aliases around a numeric conversion. hops starts at
// maxValueHops.
func readsContentLength(expression *ast.Node, typeChecker *checker.Checker, hops int) bool {
	if hops == 0 {
		return false
	}
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		return initializer != nil && readsContentLength(initializer, typeChecker, hops-1)
	}
	if ast.IsElementAccessExpression(value) {
		return isHeaders(value.Expression()) && isContentLengthKey(value.AsElementAccessExpression().ArgumentExpression, typeChecker)
	}
	if ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindPlusToken {
		return readsContentLength(value.AsPrefixUnaryExpression().Operand, typeChecker, hops-1)
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
	argument, radix := astkit.RawArgument(value, 0), astkit.RawArgument(value, 1)
	if argument != nil &&
		(coresyntaxast.IsUnshadowedGlobal(callee, "Number", typeChecker) ||
			(coresyntaxast.IsUnshadowedGlobal(callee, "parseInt", typeChecker) &&
				(radix == nil || (ast.IsNumericLiteral(radix) && radix.Text() == "10")))) {
		return readsContentLength(argument, typeChecker, hops-1)
	}
	if exported, ok := h3Export(callee, typeChecker); ok && (exported == "getHeader" || exported == "getRequestHeader") {
		return isContentLengthKey(astkit.RawArgument(value, 1), typeChecker)
	}
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "get" &&
		isHeaders(callee.Expression()) &&
		isContentLengthKey(astkit.RawArgument(value, 0), typeChecker)
}

func isHeaders(expression *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if !ast.IsPropertyAccessExpression(value) && !ast.IsElementAccessExpression(value) {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(value)
	return ok && name == "headers"
}

func isContentLengthKey(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	for hops := 0; value != nil && ast.IsIdentifier(value) && hops < maxValueHops; hops++ {
		value = sharedmisc.ConstInitializer(value, typeChecker)
	}
	return value != nil && ast.IsStringLiteralLike(value) && jskit.ToLowerCase(value.Text()) == contentLength
}

func checksOversizedBody(condition *ast.Node, typeChecker *checker.Checker) bool {
	expression := sharedmisc.UnwrapExpression(condition)
	if !ast.IsBinaryExpression(expression) {
		return false
	}
	binary := expression.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindGreaterThanToken, ast.KindGreaterThanEqualsToken:
		return readsContentLength(binary.Left, typeChecker, maxValueHops) && !readsContentLength(binary.Right, typeChecker, maxValueHops)
	case ast.KindLessThanToken, ast.KindLessThanEqualsToken:
		return readsContentLength(binary.Right, typeChecker, maxValueHops) && !readsContentLength(binary.Left, typeChecker, maxValueHops)
	default:
		return false
	}
}

func exits(statement *ast.Node) bool {
	if ast.IsThrowStatement(statement) || ast.IsReturnStatement(statement) {
		return true
	}
	if !ast.IsBlock(statement) {
		return false
	}
	for _, inner := range tsx.Statements(statement) {
		if exits(inner) {
			return true
		}
	}
	return false
}

// rejectsLargeBody: `if (Number(getHeader(event, 'content-length')) > MAX) throw createError(...)`, or h3 2.x
// `assertBodySize(event, MAX)`: a check that rejects a large request before it is parsed.
func rejectsLargeBody(statement *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIfStatement(statement) {
		return exits(statement.AsIfStatement().ThenStatement) && checksOversizedBody(statement.Expression(), typeChecker)
	}
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	expression := sharedmisc.UnwrapExpression(statement.Expression())
	if ast.IsAwaitExpression(expression) {
		expression = sharedmisc.UnwrapExpression(expression.Expression())
	}
	if !ast.IsCallExpression(expression) {
		return false
	}
	exported, ok := h3Export(sharedmisc.UnwrapExpression(tsx.Unreparse(expression.Expression())), typeChecker)
	return ok && exported == h3SizeAssertion
}

// guardedBeforeParsing: whether a statement before the reader, in its block or an enclosing one of the same handler,
// rejects large requests.
func guardedBeforeParsing(call *ast.Node, typeChecker *checker.Checker) bool {
	handler := tsx.FindAncestor(tsx.Parent(call), ast.IsFunctionLike)
	child := call
	for parent := tsx.Parent(call); parent != nil && parent != handler; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIfStatement(parent) && parent.AsIfStatement().ElseStatement == child && rejectsLargeBody(parent, typeChecker) {
			return true
		}
		if !ast.IsBlock(parent) && !ast.IsSourceFile(parent) && !ast.IsCaseClause(parent) && !ast.IsDefaultClause(parent) {
			continue
		}
		for _, statement := range tsx.Statements(parent) {
			if statement == child {
				break
			}
			if rejectsLargeBody(statement, typeChecker) {
				return true
			}
		}
	}
	return false
}

// mentionsReader is whether a file names the reader at all, cached because the check runs on every call.
var mentionsReader = rule.NewKey[bool]("R-rel-orm-drizzle.mentionsReader")

func fileMentionsReader(context *rule.Context) bool {
	return mentionsReader.InFile(context, func() bool { return strings.Contains(context.Text, h3Reader) })
}

// checkMultipartReader: Nuxt auto-imports the reader with no import to resolve, so only an explicit `h3` import counts.
func checkMultipartReader(call *ast.Node, context *rule.Context) {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if !fileMentionsReader(context) {
		return
	}
	if exported, ok := h3Export(callee, context.Checker); !ok || exported != h3Reader {
		return
	}
	if guardedBeforeParsing(call, context.Checker) {
		return
	}
	name := h3Reader
	if ast.IsIdentifier(callee) {
		name = callee.Text()
	}
	context.Report(
		callee,
		"upload-without-size-limit",
		"`"+name+"` buffers the whole multipart body in memory, and h3 applies no size limit to it. Reject requests above a byte limit first (for example from the `content-length` header), or parse the upload with a streaming parser that enforces `limits.fileSize`.",
		"",
		nil,
	)
}
