// Port of lib/reliability/swallowed-storage.ts.
// The browser-storage exemption of the swallowed-error rule: storage access throws in private mode or when it is
// blocked, and a page that cannot persist still works.
package coreresource2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// The TS returns a Set<string> that is only tested for membership.
func DeclaredNames(tryBlock *ast.Node) map[string]bool {
	names := map[string]bool{}
	relmisc.WalkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindVariableDeclaration && node.Name().Kind == ast.KindIdentifier {
			names[node.Name().Text()] = true
		}
		return false
	}, nil)
	return names
}

// Browsers throw from storage access in private mode or when storage is blocked, and the page works
// without persistence.
var browserStorageNames = map[string]bool{"localStorage": true, "sessionStorage": true}

// typeChecker is nil where the TS omits it.
func isBrowserStorage(expression *ast.Node, typeChecker *checker.Checker) bool {
	receiver := WithoutWrappers(expression)
	if receiver.Kind == ast.KindPropertyAccessExpression {
		if hostText := nodeText(receiver.Expression()); hostText == "window" || hostText == "globalThis" {
			host := receiver.Expression()
			isGlobalHost := typeChecker == nil || (host.Kind == ast.KindIdentifier && coresyntaxast.IsUnshadowedGlobal(host, host.Text(), typeChecker))
			return isGlobalHost && browserStorageNames[receiver.Name().Text()]
		}
	}
	return receiver.Kind == ast.KindIdentifier &&
		browserStorageNames[receiver.Text()] &&
		(typeChecker == nil || coresyntaxast.IsUnshadowedGlobal(receiver, receiver.Text(), typeChecker))
}

// What a swallow rule accepts without a finding. `{}` is proven; a `contextualReason` means the code looks like
// the accepted pattern but rests on a guess the author should confirm, so the finding stays, hidden by default.
// An empty ContextualReason is the missing key.
type Exemption struct {
	ContextualReason string
}

var storageGlobalNames = map[string]bool{"window": true, "globalThis": true, "localStorage": true, "sessionStorage": true}

const storageShadowReason = "This file declares a binding named like a browser global, and without type information it cannot be told apart from the real storage; confirm the call reaches browser storage."
const storageStateReason = "The try block also changes state besides storage; confirm skipping that change when storage throws is acceptable."
const storageConversionReason = "The try block converts a value with String or JSON.stringify, which can throw for some values; confirm the value is always plain."

func DeclaresAnyName(root *ast.Node, names map[string]bool) bool {
	found := false
	relmisc.WalkNodes(root, func(node *ast.Node) bool {
		switch node.Kind {
		case ast.KindVariableDeclaration, ast.KindParameter, ast.KindBindingElement, ast.KindFunctionDeclaration,
			ast.KindClassDeclaration, ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport:
			name := node.Name()
			if name != nil && name.Kind == ast.KindIdentifier && names[name.Text()] {
				found = true
			}
		}
		return found
	}, nil)
	return found
}

// Sees past the name only with a checker: a value of a primitive type converts without throwing.
func isPlainConversion(call *ast.Node, typeChecker *checker.Checker) bool {
	primitive := checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike | checker.TypeFlagsUndefined
	arguments := astkit.Arguments(call)
	return typeChecker != nil && len(arguments) == 1 && typeChecker.GetTypeAtLocation(arguments[0]).Flags()&primitive != 0
}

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

// checker is nil where the TS omits it. Returns nil where the TS returns undefined.
func OnlyTouchesBrowserStorage(tryBlock *ast.Node, typeChecker *checker.Checker) *Exemption {
	storageCalls := 0
	otherWork := false
	contextualReason := ""
	// `contextualReason ??= reason`
	assignReasonIfUnset := func(reason string) {
		if contextualReason == "" {
			contextualReason = reason
		}
	}
	locals := DeclaredNames(tryBlock)
	relmisc.WalkNodes(tryBlock, func(node *ast.Node) bool {
		if node.Kind == ast.KindAwaitExpression || node.Kind == ast.KindNewExpression || node.Kind == ast.KindThrowStatement {
			otherWork = true
		}
		if changesOuterState(node, locals) {
			assignReasonIfUnset(storageStateReason)
		}
		if node.Kind != ast.KindCallExpression {
			return false
		}
		callee := WithoutWrappers(node.Expression())
		if callee.Kind == ast.KindPropertyAccessExpression && isBrowserStorage(callee.Expression(), typeChecker) {
			storageCalls++
		} else if !slices.Contains([]string{"String", "JSON.stringify"}, strings.Join(CalleeNames(node), ".")) {
			otherWork = true
		} else if !isPlainConversion(node, typeChecker) {
			assignReasonIfUnset(storageConversionReason)
		}
		return false
	}, nil)
	if storageCalls == 0 || otherWork {
		return nil
	}
	if typeChecker == nil && DeclaresAnyName(sourceFileOf(tryBlock).AsNode(), storageGlobalNames) {
		assignReasonIfUnset(storageShadowReason)
	}
	return &Exemption{ContextualReason: contextualReason}
}
