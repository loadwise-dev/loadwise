package swallowed

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// Port of lib/reliability/swallowed-storage.ts: the browser-storage exemption of the swallowed-error rule. Storage
// access throws in private mode or when it is blocked, and a page that cannot persist still works.

// exemption is what a swallow rule accepts without a finding. An empty one is proven; a contextualReason means the code
// looks like the accepted pattern but rests on a guess the author should confirm, so the finding stays, hidden by
// default.
type exemption struct {
	contextualReason string
}

var (
	browserStorageNames = map[string]bool{"localStorage": true, "sessionStorage": true}
	storageGlobalNames  = map[string]bool{"window": true, "globalThis": true, "localStorage": true, "sessionStorage": true}
)

const (
	storageShadowReason     = "This file declares a binding named like a browser global, and without type information it cannot be told apart from the real storage; confirm the call reaches browser storage."
	storageStateReason      = "The try block also changes state besides storage; confirm skipping that change when storage throws is acceptable."
	storageConversionReason = "The try block converts a value with String or JSON.stringify, which can throw for some values; confirm the value is always plain."
)

// declaredNames mirrors declaredNames: the names the variable declarations of a try block introduce.
func declaredNames(tryBlock *ast.Node) map[string]bool {
	names := map[string]bool{}
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindVariableDeclaration && isIdentifierKind(node.Name()) {
			names[node.Name().Text()] = true
		}
		return false
	})
	return names
}

// isIdentifierKind is `ts.isIdentifier(node)` for a possibly absent node.
func isIdentifierKind(node *ast.Node) bool {
	return isKind(node, ast.KindIdentifier)
}

// isBrowserStorage mirrors isBrowserStorage.
func isBrowserStorage(context *rule.Context, expression *ast.Node) bool {
	receiver := withoutWrappers(expression)
	if receiver.Kind == ast.KindPropertyAccessExpression {
		host := receiver.Expression()
		if hostText := context.NodeText(host); hostText == "window" || hostText == "globalThis" {
			isGlobalHost := context.Checker == nil ||
				(host.Kind == ast.KindIdentifier && isUnshadowedGlobal(context.Checker, host, host.Text()))
			return isGlobalHost && browserStorageNames[receiver.Name().Text()]
		}
	}
	return receiver.Kind == ast.KindIdentifier && browserStorageNames[receiver.Text()] &&
		(context.Checker == nil || isUnshadowedGlobal(context.Checker, receiver, receiver.Text()))
}

// declaresAnyName mirrors declaresAnyName.
func declaresAnyName(root *ast.Node, names map[string]bool) bool {
	found := false
	walkNodes(root, func(node *ast.Node) bool {
		switch node.Kind {
		case ast.KindVariableDeclaration, ast.KindParameter, ast.KindBindingElement, ast.KindFunctionDeclaration,
			ast.KindClassDeclaration, ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport:
			name := node.Name()
			if isIdentifierKind(name) && names[name.Text()] {
				found = true
			}
		}
		return found
	})
	return found
}

// isPlainConversion mirrors isPlainConversion: only a checker sees past the name, because a value of a primitive type
// converts without throwing.
func isPlainConversion(context *rule.Context, call *ast.Node) bool {
	arguments := argumentsOf(call)
	if context.Checker == nil || len(arguments) != 1 {
		return false
	}
	primitive := checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike | checker.TypeFlagsUndefined
	return context.Checker.GetTypeAtLocation(arguments[0]).Flags()&primitive != 0
}

// changesOuterState mirrors changesOuterState.
func changesOuterState(node *ast.Node, locals map[string]bool) bool {
	var target *ast.Node
	switch node.Kind {
	case ast.KindBinaryExpression:
		if ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			target = node.AsBinaryExpression().Left
		}
	case ast.KindPrefixUnaryExpression:
		if operator := node.AsPrefixUnaryExpression().Operator; operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
			target = node.AsPrefixUnaryExpression().Operand
		}
	case ast.KindPostfixUnaryExpression:
		if operator := node.AsPostfixUnaryExpression().Operator; operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
			target = node.AsPostfixUnaryExpression().Operand
		}
	}
	if target == nil {
		return node.Kind == ast.KindDeleteExpression
	}
	return !(target.Kind == ast.KindIdentifier && locals[target.Text()])
}

// onlyTouchesBrowserStorage mirrors onlyTouchesBrowserStorage; ok is false where TypeScript returns undefined.
func onlyTouchesBrowserStorage(context *rule.Context, tryBlock *ast.Node) (result exemption, ok bool) {
	storageCalls := 0
	otherWork := false
	contextualReason := ""
	// `contextualReason ??= reason`
	assignReasonIfUnset := func(reason string) {
		if contextualReason == "" {
			contextualReason = reason
		}
	}
	locals := declaredNames(tryBlock)
	walkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindAwaitExpression || node.Kind == ast.KindNewExpression || node.Kind == ast.KindThrowStatement {
			otherWork = true
		}
		if changesOuterState(node, locals) {
			assignReasonIfUnset(storageStateReason)
		}
		if node.Kind != ast.KindCallExpression {
			return false
		}
		callee := withoutWrappers(node.Expression())
		if callee.Kind == ast.KindPropertyAccessExpression && isBrowserStorage(context, callee.Expression()) {
			storageCalls++
			return false
		}
		switch strings.Join(calleeNames(node), ".") {
		case "String", "JSON.stringify":
			if !isPlainConversion(context, node) {
				assignReasonIfUnset(storageConversionReason)
			}
		default:
			otherWork = true
		}
		return false
	})
	if storageCalls == 0 || otherWork {
		return exemption{}, false
	}
	if context.Checker == nil && declaresAnyName(context.File.AsNode(), storageGlobalNames) {
		assignReasonIfUnset(storageShadowReason)
	}
	return exemption{contextualReason: contextualReason}, true
}
