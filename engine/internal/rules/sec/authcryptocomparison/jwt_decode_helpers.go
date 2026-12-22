// Port of lib/security/auth-crypto/jwt-decode-helpers.ts.
package authcryptocomparison

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgeryupload"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var verifyNames = map[string]bool{"verify": true, "verifyAsync": true, "jwtVerify": true}
var clientFrameworkModules = map[string]bool{
	"react":            true,
	"react-dom":        true,
	"preact":           true,
	"vue":              true,
	"svelte":           true,
	"solid-js":         true,
	"lit":              true,
	"@angular/core":    true,
	"@angular/common":  true,
	"@angular/router":  true,
	"@remix-run/react": true,
	"next/navigation":  true,
	"next/router":      true,
}
var browserGlobals = []string{"localStorage", "sessionStorage", "window", "document"}

func isWithin(node *ast.Node, container *ast.Node) bool {
	return container.Pos() <= node.Pos() && node.End() <= container.End()
}

func isVerifyCall(node *ast.Node, context *model.SecurityRuleContext) bool {
	if name, _ := coresyntaxast.CalleeName(node, nil); verifyNames[name] {
		return true
	}
	if requestforgeryupload.FastJwtFactoryCall(calleeOf(node), "createVerifier", context) != nil {
		return true
	}
	info := secexposure.LibraryInfo(node, context)
	if info == nil || stringValue(info.Module) == "" {
		return false
	}
	if *info.Module != "jsonwebtoken" && *info.Module != "@nestjs/jwt" {
		return false
	}
	name := info.Method
	if name == nil {
		name = info.Exported
	}
	return name != nil && (*name == "verify" || *name == "verifyAsync")
}

// Whether the token is verified in `scope` before `until`, a source position, without descending
// into nested functions.
func isVerifiedInside(scope *ast.Node, tokenText string, until int, context *model.SecurityRuleContext) bool {
	verified := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if verified {
			return
		}
		if node != scope && ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) &&
			node.End() <= until &&
			isVerifyCall(node, context) &&
			astkit.Argument(node, 0) != nil &&
			context.NodeText(astkit.Argument(node, 0)) == tokenText {
			verified = true
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return verified
}

func isClientSideFile(sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	statements := tsx.Statements(sourceFile.AsNode())
	if len(statements) > 0 {
		first := statements[0]
		if ast.IsExpressionStatement(first) &&
			ast.IsStringLiteralLike(first.Expression()) &&
			first.Expression().Text() == "use client" {
			return true
		}
	}
	for _, statement := range statements {
		if ast.IsImportDeclaration(statement) &&
			ast.IsStringLiteralLike(statement.AsImportDeclaration().ModuleSpecifier) &&
			clientFrameworkModules[statement.AsImportDeclaration().ModuleSpecifier.Text()] {
			return true
		}
	}
	if !secexposure.FileMentions(sourceFile, browserGlobals) {
		return false
	}
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsIdentifier(node) && slices.ContainsFunc(browserGlobals, func(name string) bool {
			return coresyntaxast.IsUnshadowedGlobal(node, name, typeChecker)
		}) {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	return found
}

func isRejectionReturnValue(expression *ast.Node) bool {
	if expression == nil {
		return true
	}
	inner := ast.SkipOuterExpressions(tsx.Unreparse(expression), ast.OEKAll)
	if inner.Kind == ast.KindFalseKeyword ||
		inner.Kind == ast.KindNullKeyword ||
		(ast.IsIdentifier(inner) && inner.Text() == "undefined") {
		return true
	}
	for ast.IsCallExpression(inner) {
		name, _ := coresyntaxast.CalleeName(inner, nil)
		if name == "sendStatus" || name == "status" {
			return true
		}
		if !ast.IsPropertyAccessExpression(calleeOf(inner)) {
			break
		}
		inner = ast.SkipOuterExpressions(receiverOf(calleeOf(inner)), ast.OEKAll)
	}
	return false
}

// isCalleeNamed is `calleeName(call) === name`.
func isCalleeNamed(call *ast.Node, name string) bool {
	called, ok := coresyntaxast.CalleeName(call, nil)
	return ok && called == name
}

func isRejectionOnlyBranch(branch *ast.Node) bool {
	rejectsOnly := true
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if !rejectsOnly {
			return
		}
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) && !isRejectionReturnValue(node.Expression()) {
			rejectsOnly = false
			return
		}
		if ast.IsCallExpression(node) && isCalleeNamed(node, "next") {
			rejectsOnly = false
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(branch)
	return rejectsOnly
}

func isRejectionOnlyIf(statement *ast.Node) bool {
	ifStatement := statement.AsIfStatement()
	if !isRejectionOnlyBranch(ifStatement.ThenStatement) {
		return false
	}
	return ifStatement.ElseStatement == nil || isRejectionOnlyBranch(ifStatement.ElseStatement)
}

type subsequentOutcome string

const (
	outcomeVerified   subsequentOutcome = "verified"
	outcomeTerminated subsequentOutcome = "terminated"
	outcomeContinue   subsequentOutcome = "continue"
)

func scanSubsequentStatements(statements []*ast.Node, current *ast.Node, tokenText string, context *model.SecurityRuleContext) subsequentOutcome {
	index := slices.Index(statements, current)
	if index == -1 {
		return outcomeTerminated
	}
	for position := index + 1; position < len(statements); position++ {
		statement := statements[position]
		if isVerifiedInside(statement, tokenText, statement.End(), context) {
			return outcomeVerified
		}
		if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
			return outcomeTerminated
		}
	}
	return outcomeContinue
}

func isVerifiedForClaim(claim *ast.Node, scope *ast.Node, tokenText string, isClientJwtDecode bool, context *model.SecurityRuleContext) bool {
	if isClientJwtDecode {
		return true
	}
	if isVerifiedInside(scope, tokenText, context.Start(claim), context) {
		return true
	}
	current := claim
	for current != nil && current != scope {
		if ast.IsReturnStatement(current) || ast.IsArrowFunction(current) {
			return false
		}
		parent := tsx.Parent(current)
		if parent == nil || !(ast.IsBlock(parent) || ast.IsSourceFile(parent) || ast.IsCaseClause(parent)) {
			current = parent
			continue
		}
		if ast.IsIfStatement(current) && isWithin(claim, current.AsIfStatement().Expression) && !isRejectionOnlyIf(current) {
			return false
		}
		if !ast.IsStatement(current) {
			return false
		}
		outcome := scanSubsequentStatements(tsx.Statements(parent), current, tokenText, context)
		if outcome == outcomeVerified {
			return true
		}
		if outcome == outcomeTerminated {
			return false
		}
		current = parent
	}
	return false
}
