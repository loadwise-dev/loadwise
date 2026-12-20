// Port of lib/security/injection/mysql-clients.ts.
package injection

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// libraryCallOf is SecurityRuleContext['libraryCall']: the library call a node stands for, or nil.
type libraryCallOf = func(call *ast.Node) *model.LibraryCall

const valueEscapeHelper = "escape"

var escapeHelpers = map[string]bool{valueEscapeHelper: true, "escapeId": true}

// IsMysqlModule reports the `mysql` and `mysql2` modules; module is "" when the TypeScript passes undefined.
func IsMysqlModule(module string) bool {
	return module == "mysql" || module == "mysql2" || strings.HasPrefix(module, "mysql2/")
}

// moduleOf is `library?.module` with "" for undefined.
func moduleOf(library *model.LibraryCall) string {
	if library == nil || library.Module == nil {
		return ""
	}
	return *library.Module
}

// IsMysqlFactory: created is a CallExpression or NewExpression node.
func IsMysqlFactory(created *ast.Node, libraryCall libraryCallOf) bool {
	return ast.IsCallExpression(created) && IsMysqlModule(moduleOf(libraryCall(created)))
}

const scalarTypeFlags = checker.TypeFlagsStringLike |
	checker.TypeFlagsNumberLike |
	checker.TypeFlagsBooleanLike |
	checker.TypeFlagsBigIntLike |
	checker.TypeFlagsNull |
	checker.TypeFlagsUndefined

func scalarType(candidate *checker.Type) bool {
	if candidate.IsUnion() {
		for _, member := range candidate.Types() {
			if !scalarType(member) {
				return false
			}
		}
		return true
	}
	return coresyntaxast.HasBitFlag(candidate.Flags(), scalarTypeFlags)
}

// `escape()` expands an object into `key` = 'value' pairs, so a request body `{ "password": 1 }`
// turns `password = ?` into an always-true comparison. Only a value that cannot be an object is
// quoted as one literal. argument is nil when the call has none.
func scalarArgument(argument *ast.Node, typeChecker *checker.Checker) bool {
	if argument == nil || ast.IsSpreadElement(argument) {
		return false
	}
	value := skipOuterExpressions(argument)
	if ast.IsStringLiteral(value) || ast.IsNoSubstitutionTemplateLiteral(value) || ast.IsTemplateExpression(value) {
		return true
	}
	if ast.IsCallExpression(value) {
		callee := tsx.Unreparse(value.Expression())
		if coresyntaxast.IsUnshadowedGlobal(callee, "String", typeChecker) || coresyntaxast.IsUnshadowedGlobal(callee, "Number", typeChecker) {
			return true
		}
	}
	return scalarType(typeChecker.GetTypeAtLocation(value))
}

// `mysql.escape(value)`, `pool.escape(value)` or `connection.escapeId(name)`: the driver quotes the
// value as a literal or the name as an identifier. A project's own `escape()` earns no credit.
func isMysqlEscape(node *ast.Node, context PlaceholderContext) bool {
	libraryCall := context.LibraryCall
	escape := skipOuterExpressions(node)
	if libraryCall == nil || !ast.IsCallExpression(escape) {
		return false
	}
	library := libraryCall(escape)
	helper := CalledExport(library)
	if helper == "" {
		helper = MethodName(escape)
	}
	if !escapeHelpers[helper] {
		return false
	}
	if helper == valueEscapeHelper {
		var firstArgument *ast.Node
		if arguments := tsx.Arguments(escape); len(arguments) > 0 {
			firstArgument = arguments[0]
		}
		if !scalarArgument(firstArgument, context.Checker) {
			return false
		}
	}
	if IsMysqlModule(moduleOf(library)) {
		return true
	}
	callee := skipOuterExpressions(escape.Expression())
	var receiver *ast.Node
	if ast.IsPropertyAccessExpression(callee) {
		receiver = tsx.Unreparse(callee.Expression())
	}
	return CreatedBy(receiver, func(created *ast.Node) bool { return IsMysqlFactory(created, libraryCall) }, context.Checker, 0)
}
