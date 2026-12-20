// Port of lib/performance/request/ky-calls.ts.
package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// ky requests: `ky(url, options)` and `ky.get(url, options)` through the default export. Instances from
// `ky.create()`/`ky.extend()` are left out because their defaults are set elsewhere.

var kyExports = map[string]bool{"default": true, "*": true}
var kyMethods = map[string]bool{"get": true, "post": true, "put": true, "patch": true, "head": true, "delete": true}

// IsKyCall ports isKyCall.
func IsKyCall(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	isMethod := ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee)
	if isMethod {
		name, _ := coresyntaxast.StaticMemberName(callee)
		if !kyMethods[name] {
			return false
		}
	}
	target := callee
	if isMethod {
		target = sharedmisc.UnwrapExpression(callee.Expression())
	}
	binding := coresyntaxast.ResolveImportedBinding(target, typeChecker, nil)
	if binding == nil || binding.Module != "ky" {
		return false
	}
	exported := ""
	if binding.Exported != nil {
		exported = *binding.Exported
	}
	return kyExports[exported]
}
