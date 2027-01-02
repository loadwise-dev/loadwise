package requestnode

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Bound caller lookup to a helper and its public wrapper.
const windowUpdateCallerDepth = 2

func blocksWindowUpdate(context *rule.Context, call *ast.Node, remaining int) bool {
	owner := asyncOwner(call)
	if owner == nil || conditionalWindowWork(call, owner) || blockingContext(call, context, "child_process") != "" {
		return false
	}
	if sendsWindowUpdateAfter(context, owner, call) {
		return true
	}
	if remaining == 0 {
		return false
	}
	for _, caller := range CallersOf(context, owner) {
		if ast.IsAwaitExpression(caller.Parent) && blocksWindowUpdate(context, caller, remaining-1) {
			return true
		}
	}
	return false
}

// A later send may run only when a short-circuit or branch skipped the
// blocking work. Check each awaited wrapper as well as the process call.
func conditionalWindowWork(call, owner *ast.Node) bool {
	for node, parent := call, tsx.Parent(call); node != owner; node, parent = parent, tsx.Parent(parent) {
		switch {
		case ast.IsParameterDeclaration(parent), ast.IsBindingElement(parent):
			return true
		case ast.IsOptionalChain(parent) && tsx.Unreparse(parent.Expression()) != node:
			return true
		case ast.IsConditionalExpression(parent):
			if node != tsx.Unreparse(parent.AsConditionalExpression().Condition) {
				return true
			}
		case ast.IsLogicalOrCoalescingBinaryExpression(parent), ast.IsLogicalOrCoalescingAssignmentExpression(parent):
			if node == tsx.Unreparse(parent.AsBinaryExpression().Right) {
				return true
			}
		}
	}
	return false
}

func sendsWindowUpdateAfter(context *rule.Context, owner, call *ast.Node) bool {
	// Exclude one-shot callbacks such as app.whenReady().then(...).
	if !ast.IsMethodDeclaration(owner) && !(ast.IsFunctionDeclaration(owner) && ast.HasSyntacticModifier(owner, ast.ModifierFlagsExport)) {
		return false
	}
	statement := tsx.FindAncestor(call, ast.IsStatement)
	if statement == nil || statement.Parent != owner.Body() || !(ast.IsVariableStatement(statement) || ast.IsExpressionStatement(statement)) {
		return false
	}
	sends := false
	forEachDirectCall(owner.Body(), func(candidate *ast.Node) {
		if sends || candidate.Pos() < statement.End() {
			return
		}
		method, ok := coresyntaxast.MemberAccess(candidate.Expression())
		if !ok || method.Name != "send" {
			return
		}
		contents, ok := coresyntaxast.MemberAccess(method.Receiver)
		if !ok || contents.Name != "webContents" {
			return
		}
		window := securitybindings.DeclaredTypeImport(contents.Receiver, context.Checker)
		sends = window != nil && (window.Module == "electron" || window.Module == "electron/main") &&
			window.Exported != nil && *window.Exported == "BrowserWindow"
	})
	return sends
}
