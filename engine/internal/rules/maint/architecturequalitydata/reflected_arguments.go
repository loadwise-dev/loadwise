package architecturequalitydata

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const reflectArguments = 3

// The names under which modules commonly export the saved methods; the import shows no more than the name.
var savedReflectNames = map[string]string{"ReflectApply": "apply", "ReflectConstruct": "construct"}

// isForwardedThroughReflect recognizes `Reflect.apply(target, this, arguments)` and
// `Reflect.construct(target, arguments, new.target)`, also when the method was saved under another name,
// as code does that a page must not be able to intercept.
func isForwardedThroughReflect(value, call *ast.Node) bool {
	if !ast.IsCallExpression(call) {
		return false
	}
	passed := tsx.Arguments(call)
	if len(passed) != reflectArguments {
		return false
	}
	if passed[2] == value && passed[1].Kind == ast.KindThisKeyword {
		return isReflectMethod(call.Expression(), "apply")
	}
	return passed[1] == value && isNewTarget(passed[2]) && isReflectMethod(call.Expression(), "construct")
}

func isNewTarget(node *ast.Node) bool {
	return ast.IsMetaProperty(node) && node.AsMetaProperty().KeywordToken == ast.KindNewKeyword
}

func isReflectMethod(callee *ast.Node, method string) bool {
	callee = sharedmisc.UnwrapExpression(callee)
	name := callee
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
		owner := sharedmisc.UnwrapExpression(callee.Expression())
		if ast.IsIdentifier(owner) && owner.Text() == "Reflect" {
			return name.Text() == method
		}
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	return savedReflectNames[name.Text()] == method || savesReflectMethod(ast.GetSourceFileOfNode(callee).Text(), name.Text(), method)
}

// savesReflectMethod looks for `name = Reflect.apply`, `name: Reflect.apply` and `{ apply: name } = Reflect`.
func savesReflectMethod(text, name, method string) bool {
	quoted := regexp.QuoteMeta(name)
	destructured := method + `\s*:\s*` + quoted
	if name == method {
		destructured = method
	}
	saved := maintanalysis.IdentifierPattern(`(?:^|[^\w$.])` + quoted + `\s*[:=]\s*Reflect\.` + method + `(?:[^\w$]|$)` +
		`|\{(?:[^{}]*[\s,])?` + destructured + `\s*(?:,[^{}]*)?\}\s*=\s*Reflect\s*(?:[;,\n]|$)`)
	return saved.MatchString(text)
}
