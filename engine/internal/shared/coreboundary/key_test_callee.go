// Which callees test whether a key is present, as `'user' in req.body` does.
package coreboundary

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

var keyTestFunctions = map[string]bool{"has": true, "hasIn": true}
var keyTestModules = map[string]bool{"lodash": true, "lodash-es": true, "underscore": true}

// `lodash/has`, `lodash-es/hasIn` and `lodash.has` export the one function. Go's regexp is exact here: the pattern has
// no class, assertion or dot other than the escaped ones.
var keyTestFunctionModule = regexp.MustCompile(`^(?:lodash(?:-es)?/(?:has|hasIn)(?:\.js)?|lodash\.(?:has|hasin))$`)

func isWholeModule(exported *string) bool {
	return exported != nil && (*exported == "*" || *exported == "default")
}

// `const has = lodashHas;` keeps the guard of the binding it names. Only immutable aliases are followed, and
// only a few hops, so a local function that happens to be called `has` still ends at itself.
func followConstAliases(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := identifier
	for hop := 0; hop < coreresource.MAX_ALIAS_DEPTH; hop++ {
		initializer := coreresource.ConstInitializer(current, typeChecker)
		if initializer == nil {
			break
		}
		target := skipOuterExpressions(initializer)
		if !ast.IsIdentifier(target) {
			break
		}
		current = target
	}
	return current
}

// `_.has` from lodash or underscore, an imported lodash `has`, `Object.hasOwn` or `Reflect.has`. Any other
// function named `has` may answer something else than whether the key is there.
func isKeyTestCallee(callee *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(callee) {
		origin := followConstAliases(callee, typeChecker)
		binding := securitybindings.ImportedFrom(origin, typeChecker)
		if binding == nil {
			binding = requiredMemberBinding(origin, typeChecker)
		}
		if binding == nil {
			return false
		}
		if keyTestFunctionModule.MatchString(binding.Module) {
			return isWholeModule(binding.Exported)
		}
		exported := ""
		if binding.Exported != nil {
			exported = *binding.Exported
		}
		return keyTestModules[binding.Module] && keyTestFunctions[exported]
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	receiver := skipOuterExpressions(expressionOf(callee))
	if !ast.IsIdentifier(receiver) {
		return false
	}
	method := callee.Name().Text()
	if method == "hasOwn" {
		return coresyntaxast.IsUnshadowedGlobal(receiver, "Object", typeChecker)
	}
	if method == "has" && coresyntaxast.IsUnshadowedGlobal(receiver, "Reflect", typeChecker) {
		return true
	}
	binding := securitybindings.ImportedFrom(followConstAliases(receiver, typeChecker), typeChecker)
	return binding != nil && isWholeModule(binding.Exported) && keyTestModules[binding.Module] && keyTestFunctions[method]
}
