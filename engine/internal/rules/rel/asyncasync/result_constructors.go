// Port of lib/performance/async/result-constructors.ts.
package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

var eitherConstructors = jskit.SetOf("left", "right")
var optionConstructors = jskit.SetOf("some")

// fp-ts builds these values synchronously as plain tagged objects, never thenables. Without the
// package installed their calls read as `any`, which is otherwise treated as a possible thenable.
var resultConstructors = map[string]map[string]bool{
	"fp-ts/Either":     eitherConstructors,
	"fp-ts/lib/Either": eitherConstructors,
	"fp-ts/Option":     optionConstructors,
	"fp-ts/lib/Option": optionConstructors,
}

// `E.right(value)` with `import * as E from 'fp-ts/Either'`, or `right(value)` imported by name.
func isResultConstructorCall(expression *ast.Node, typeChecker *checker.Checker) bool {
	call := coresyntaxast.SkipParentheses(expression)
	if call.Kind != ast.KindCallExpression {
		return false
	}
	callee := coresyntaxast.SkipParentheses(expressionOf(call))
	namespaced := callee.Kind == ast.KindPropertyAccessExpression
	receiver := callee
	if namespaced {
		receiver = coresyntaxast.SkipParentheses(expressionOf(callee))
	}
	binding := securitybindings.ImportedFrom(receiver, typeChecker)
	if binding == nil {
		return false
	}
	isNamespaceImport := binding.Exported != nil && *binding.Exported == "*"
	if isNamespaceImport != namespaced {
		return false
	}
	var constructor string
	if namespaced {
		constructor = callee.Name().Text()
	} else if binding.Exported != nil {
		constructor = *binding.Exported
	} else {
		return false
	}
	return resultConstructors[binding.Module][constructor]
}
