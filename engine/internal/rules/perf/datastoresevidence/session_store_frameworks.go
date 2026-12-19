// Port of lib/performance/datastores/session-store-frameworks.ts.
// session-memory-store for framework session storages: Remix / React Router
// `createMemorySessionStorage()` and AdonisJS `defineConfig({ store: 'memory' })`.
package datastoresevidence

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/seccore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const (
	sessionStoreFrameworksRuleID = "session-memory-store"
	maxAliasDepth                = 8
	adonisSession                = "@adonisjs/session"
)

// Flags whose truth says the process is not production, or is production.
var (
	nonProductionFlags = jsre.MustCompile("^(?:isDev|isDevelopment|isTest|isLocal|DEV)$", "")
	productionFlags    = jsre.MustCompile("^(?:isProd|isProduction|PROD)$", "")
	environmentName    = jsre.MustCompile("(?:NODE_ENV|MODE)$", "")
)

const (
	remixMessage  = "`createMemorySessionStorage()` keeps sessions in process memory: they grow without bound, are lost on restart and are not shared across instances. Use cookie, file or database-backed session storage."
	adonisMessage = "The active Adonis session store is `'memory'`, so sessions live in process memory: they are lost on restart and not shared across instances. Use the cookie, redis or database store."
)

// `a && b` holds only when both hold, so one side that says which environment it is decides, unless
// the sides disagree. `a || b` says something only when both sides say the same.
func logicalMeansNonProduction(left, right core.Tristate, conjunction bool) core.Tristate {
	if conjunction {
		if left.IsUnknown() {
			return right
		}
		if right.IsUnknown() {
			return left
		}
	}
	if left == right {
		return left
	}
	return core.TSUnknown
}

// True when the condition holding means a non-production process, false when it means production,
// undefined when it says neither.
func meansNonProduction(condition *ast.Node) core.Tristate {
	expression := ast.SkipOuterExpressions(condition, ast.OEKAll)
	if ast.IsPrefixUnaryExpression(expression) && expression.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		inner := meansNonProduction(tsx.Unreparse(expression.AsPrefixUnaryExpression().Operand))
		if inner.IsUnknown() {
			return core.TSUnknown
		}
		return core.BoolToTristate(!inner.IsTrue())
	}
	if ast.IsIdentifier(expression) || ast.IsPropertyAccessExpression(expression) {
		identifier := expression
		if ast.IsPropertyAccessExpression(expression) {
			identifier = expression.Name()
		}
		if nonProductionFlags.Test(identifier.Text()) {
			return core.TSTrue
		}
		if productionFlags.Test(identifier.Text()) {
			return core.TSFalse
		}
		return core.TSUnknown
	}
	if !ast.IsBinaryExpression(expression) {
		return core.TSUnknown
	}
	binary := expression.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	left, right := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)
	if operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken {
		return logicalMeansNonProduction(meansNonProduction(left), meansNonProduction(right), operator == ast.KindAmpersandAmpersandToken)
	}
	equality := operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken
	inequality := operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken
	if !equality && !inequality {
		return core.TSUnknown
	}
	environment, literal := left, right
	if !ast.IsStringLiteralLike(right) {
		environment, literal = right, left
	}
	if !ast.IsStringLiteralLike(literal) || !environmentName.Test(tsx.Text(ast.GetSourceFileOfNode(environment), environment)) {
		return core.TSUnknown
	}
	equalsNonProduction := literal.Text() != "production"
	return core.BoolToTristate(equality == equalsNonProduction)
}

// Only on the non-production branch of an environment check: the then-branch of `NODE_ENV ===
// 'test'`, the else-branch of `NODE_ENV === 'production'`, or the right side of `isDev && ...`.
func isNonProductionBranch(node *ast.Node) bool {
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIfStatement(parent) || ast.IsConditionalExpression(parent) {
			var condition, whenTrue, whenFalse *ast.Node
			if ast.IsIfStatement(parent) {
				statement := parent.AsIfStatement()
				condition, whenTrue, whenFalse = statement.Expression, statement.ThenStatement, statement.ElseStatement
			} else {
				conditional := parent.AsConditionalExpression()
				condition, whenTrue, whenFalse = conditional.Condition, conditional.WhenTrue, conditional.WhenFalse
			}
			nonProduction := meansNonProduction(tsx.Unreparse(condition))
			if (child == tsx.Unreparse(whenTrue) && nonProduction.IsTrue()) || (child == tsx.Unreparse(whenFalse) && nonProduction.IsFalse()) {
				return true
			}
		} else if ast.IsBinaryExpression(parent) && child == tsx.Unreparse(parent.AsBinaryExpression().Right) {
			binary := parent.AsBinaryExpression()
			nonProduction := meansNonProduction(tsx.Unreparse(binary.Left))
			if binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken && nonProduction.IsTrue() {
				return true
			}
			if binary.OperatorToken.Kind == ast.KindBarBarToken && nonProduction.IsFalse() {
				return true
			}
		}
	}
	return false
}

// `store: 'memory'` on the options of `defineConfig` from @adonisjs/session. A const alias of the
// string names the same store, because a const binding cannot change after it is read.
func adonisStoreValue(expression *ast.Node, context *rule.Context) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	for depth := 0; depth < maxAliasDepth && ast.IsIdentifier(value); depth++ {
		initializer := sharedmisc.ConstInitializer(value, context.Checker)
		if initializer == nil {
			break
		}
		value = initializer
	}
	return value
}

func adonisMemoryStore(call *ast.Node, context *rule.Context) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	options := sharedmisc.SingleUseConstValue(tsx.Unreparse(arguments[0]), context.Checker, nil)
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	if slices.ContainsFunc(options.Properties(), ast.IsGetAccessorDeclaration) {
		return nil
	}
	store, unknown := coresyntaxast.EffectiveProperty(options, "store", &coresyntaxast.EffectivePropertyOptions{
		GuardSpreadGetters: true,
		ResolveSpread: func(expression *ast.Node) *ast.Node {
			return sharedmisc.SingleUseConstValue(expression, context.Checker, nil)
		},
	}, 0)
	if store == nil || unknown || !ast.IsPropertyAssignment(store) {
		return nil
	}
	value := adonisStoreValue(tsx.Unreparse(store.Initializer()), context)
	if ast.IsStringLiteralLike(value) && value.Text() == "memory" {
		return store
	}
	return nil
}

func checkFrameworkSessionStore(call *ast.Node, context *rule.Context) {
	callee := tsx.Unreparse(call.Expression())
	binding := coresyntaxast.ImportedMember(callee, context.Checker)
	if binding == nil || binding.Exported == nil {
		return
	}
	remixSessionModules := []string{"@remix-run/node", "@remix-run/cloudflare", "@remix-run/deno", "react-router"}
	isRemix := slices.Contains(remixSessionModules, binding.Module) && *binding.Exported == "createMemorySessionStorage"
	var adonisStore *ast.Node
	if binding.Module == adonisSession && *binding.Exported == "defineConfig" {
		adonisStore = adonisMemoryStore(call, context)
	}
	if !isRemix && adonisStore == nil {
		return
	}
	if seccore.CreateFileContext(context).IsTestSource() || isNonProductionBranch(call) {
		return
	}
	if isRemix {
		context.Report(callee, sessionStoreFrameworksRuleID, remixMessage, "", nil)
	} else if adonisStore != nil {
		context.Report(adonisStore, sessionStoreFrameworksRuleID, adonisMessage, "", nil)
	}
}
