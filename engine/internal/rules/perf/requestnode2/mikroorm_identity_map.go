package requestnode2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestwebhook"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A MikroORM EntityManager read whose entities are only returned or serialized wastes
// change tracking. Any sign the entities are changed or persisted keeps it quiet.
const ruleID = "mikroorm-missing-identity-map-bypass"

// The argument index of the options object for each EntityManager read.
var optionsIndexByMethod = map[string]int{"find": 2, "findAll": 1, "findAndCount": 2}
var mikroOrmPackages = []string{
	"@mikro-orm/core", "@mikro-orm/knex", "@mikro-orm/sql", "@mikro-orm/postgresql", "@mikro-orm/mysql",
	"@mikro-orm/mariadb", "@mikro-orm/sqlite", "@mikro-orm/better-sqlite", "@mikro-orm/libsql", "@mikro-orm/mssql", "@mikro-orm/mongodb",
}
var entityManagerTypes = []string{"EntityManager", "SqlEntityManager", "MongoEntityManager"}

const bypassOption = "disableIdentityMap"

// Population and locking can affect managed entities. An explicit bypass setting is a choice.
var trackingOptions = map[string]bool{"populate": true, "lockMode": true, bypassOption: true}

type readOnlyUse string

const (
	returnUse    readOnlyUse = "return"
	serializeUse readOnlyUse = "serialize"
)

func isEntityManager(receiver *ast.Node, context *rule.Context) bool {
	return isPackageType(context, receiver, mikroOrmPackages, entityManagerTypes) || relcore.DeclaredMikroOrmManager(receiver, context.Checker)
}

// No options, or an object literal without spreads, computed keys or an option that needs tracking.
func canBypassIdentityMap(options *ast.Node) bool {
	if options == nil {
		return true
	}
	object := ast.SkipOuterExpressions(options, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(object) {
		return false
	}
	for _, property := range object.Properties() {
		if ast.IsSpreadAssignment(property) {
			return false
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		// A managed refresh affects existing entities, unlike a detached read.
		if name == "refresh" {
			if !ast.IsPropertyAssignment(property) || ast.SkipOuterExpressions(tsx.Unreparse(property.Initializer()), ast.OEKAll).Kind != ast.KindFalseKeyword {
				return false
			}
			continue
		}
		if !known || trackingOptions[name] {
			return false
		}
	}
	return true
}

func returnsFromHandler(returned *ast.Node) bool {
	owner := tsx.Parent(returned)
	if !ast.IsArrowFunction(owner) {
		owner = tsx.FindAncestor(returned, ast.IsFunctionLike)
	}
	return owner != nil && requestsources.IsRequestHandler(owner)
}

func isSerializedExpression(node *ast.Node) bool {
	current := sharedmisc.OutermostExpression(node)
	for tsx.Parent(current) != nil {
		parent := tsx.Parent(current)
		if requestwebhook.IsJsonSerializationCall(parent, current) || requestwebhook.IsResponseBodyAssignment(parent, current) {
			return true
		}
		if (ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == current) ||
			(ast.IsShorthandPropertyAssignment(parent) && parent.Name() == current) || ast.IsSpreadAssignment(parent) || ast.IsSpreadElement(parent) {
			current = sharedmisc.OutermostExpression(tsx.Parent(parent))
			continue
		}
		if ast.IsArrayLiteralExpression(parent) {
			current = sharedmisc.OutermostExpression(parent)
			continue
		}
		// A literal the request handler returns is the response body, so the entities it holds are serialized.
		if (ast.IsReturnStatement(parent) && tsx.Unreparse(parent.Expression()) == current) || (ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == current) {
			return returnsFromHandler(current)
		}
		return false
	}
	return false
}

func directUse(outer *ast.Node) readOnlyUse {
	parent := tsx.Parent(outer)
	if (ast.IsReturnStatement(parent) && tsx.Unreparse(parent.Expression()) == outer) || (ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == outer) {
		return returnUse
	}
	if isSerializedExpression(outer) {
		return serializeUse
	}
	return ""
}

func memberChainEnd(access *ast.Node) *ast.Node {
	end := sharedmisc.OutermostExpression(access)
	for {
		parent := tsx.Parent(end)
		if !(ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) || tsx.Unreparse(parent.Expression()) != end {
			return end
		}
		end = sharedmisc.OutermostExpression(parent)
	}
}

// An indexed entity or a member of it is changed or escapes where its later changes and flushes go unseen.
func exposesEntity(access *ast.Node) bool {
	if !ast.IsElementAccessExpression(access) {
		return false
	}
	end := memberChainEnd(access)
	holder := tsx.Parent(end)
	return ast.IsAssignmentTarget(end) || ast.IsDeleteExpression(holder) ||
		(ast.IsVariableDeclaration(holder) && tsx.Unreparse(holder.Initializer()) == end) ||
		(ast.IsBinaryExpression(holder) && tsx.Unreparse(holder.AsBinaryExpression().Right) == end) ||
		(ast.IsCallExpression(holder) && !requestwebhook.IsJsonSerializationCall(holder, end)) ||
		ast.IsNewExpression(holder) || ast.IsPropertyAssignment(holder) || ast.IsArrayLiteralExpression(holder) ||
		ast.IsSpreadElement(holder) || ast.IsSpreadAssignment(holder)
}

func transformedResultUse(call *ast.Node, context *rule.Context, visited map[*ast.Node]bool) readOnlyUse {
	mappedOuter := sharedmisc.OutermostExpression(call)
	direct := directUse(mappedOuter)
	if direct == returnUse {
		if returnsFromHandler(mappedOuter) {
			return returnUse
		}
		return ""
	}
	if direct == serializeUse {
		return serializeUse
	}
	nextDeclaration := requestwebhook.InitializedVariable(mappedOuter)
	if nextDeclaration == nil || visited[nextDeclaration] {
		return ""
	}
	visited[nextDeclaration] = true
	return variableUseForDeclaration(nextDeclaration, "rows", context, visited)
}

func safeMemberCallUse(member *ast.Node, context *rule.Context, visited map[*ast.Node]bool) (readOnlyUse, bool) {
	parent := tsx.Parent(member)
	if !ast.IsPropertyAccessExpression(member) || !ast.IsCallExpression(parent) || tsx.Unreparse(parent.Expression()) != member {
		return "", true
	}
	mapped := transformedResultUse(parent, context, visited)
	if ast.IsVariableDeclaration(tsx.Parent(sharedmisc.OutermostExpression(parent))) && mapped == "" {
		return "", false
	}
	return mapped, true
}

// memberAccessUse is how a read through a member of the entity uses it, when that read keeps the entity unchanged.
func memberAccessUse(access *ast.Node, context *rule.Context, visited map[*ast.Node]bool) (readOnlyUse, bool) {
	if exposesEntity(access) || !requestwebhook.IsSafeMemberUse(access, true, context.Checker, true) {
		return "", false
	}
	end := memberChainEnd(access)
	if requestwebhook.IsJsonSerializationCall(tsx.Parent(end), end) {
		return serializeUse, true
	}
	return safeMemberCallUse(access, context, visited)
}

// A variable holding the result may only be read, checked, returned or serialized, never
// assigned, passed on, or asked to run an entity method.
func variableUseForDeclaration(declaration *ast.Node, kind string, context *rule.Context, visited map[*ast.Node]bool) readOnlyUse {
	var use readOnlyUse
	for _, reference := range requestnode.BindingUses(declaration, context.Checker) {
		result := sharedmisc.OutermostExpression(reference)
		parent := tsx.Parent(result)
		if ast.IsAssignmentTarget(result) {
			return ""
		}
		var rows *ast.Node
		if kind == "tuple" {
			rows = storedRowsBinding(result)
		}
		if rows != nil {
			rowsUse := variableUseForDeclaration(rows, "rows", context, map[*ast.Node]bool{rows: true})
			if rowsUse == "" {
				return ""
			}
			if use == "" {
				use = rowsUse
			}
			continue
		}
		if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && tsx.Unreparse(parent.Expression()) == result {
			memberUse, ok := memberAccessUse(parent, context, visited)
			if !ok {
				return ""
			}
			if use == "" {
				use = memberUse
			}
			continue
		}
		if ast.IsReturnStatement(parent) && tsx.Unreparse(parent.Expression()) == result {
			if !returnsFromHandler(parent) {
				return ""
			}
			use = returnUse
			continue
		}
		if isSerializedExpression(result) {
			if use == "" {
				use = serializeUse
			}
			continue
		}
		if !requestwebhook.IsSafeTruthinessCheck(result, parent) {
			return ""
		}
	}
	return use
}

func variableUse(outer *ast.Node, context *rule.Context) readOnlyUse {
	declaration := requestwebhook.InitializedVariable(outer)
	if declaration == nil {
		return ""
	}
	return variableUseForDeclaration(declaration, "rows", context, map[*ast.Node]bool{declaration: true})
}

func destructuredFindAndCountRows(outer *ast.Node) *ast.Node {
	declaration := tsx.Parent(outer)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != outer || !ast.IsArrayBindingPattern(declaration.Name()) {
		return nil
	}
	elements := declaration.Name().Elements()
	if len(elements) == 0 {
		return nil
	}
	first := elements[0]
	if !ast.IsBindingElement(first) || first.AsBindingElement().DotDotDotToken != nil || first.Name() == nil || !ast.IsIdentifier(first.Name()) {
		return nil
	}
	return first
}

func awaitedResult(call *ast.Node) *ast.Node {
	outer := call
	for ast.IsAwaitExpression(tsx.Parent(outer)) || ast.IsParenthesizedExpression(tsx.Parent(outer)) {
		outer = tsx.Parent(outer)
	}
	return outer
}

func storedRowsBinding(tuple *ast.Node) *ast.Node {
	access := tsx.Parent(tuple)
	if ast.IsElementAccessExpression(access) && tsx.Unreparse(access.Expression()) == tuple {
		if name, _ := coresyntaxast.StaticMemberName(access); name == "0" {
			return requestwebhook.InitializedVariable(sharedmisc.OutermostExpression(access))
		}
	}
	return destructuredFindAndCountRows(tuple)
}

// The [rows, count] tuple: the destructured rows binding, otherwise the stored tuple.
func findAndCountUse(outer *ast.Node, context *rule.Context) readOnlyUse {
	if rows := destructuredFindAndCountRows(outer); rows != nil {
		return variableUseForDeclaration(rows, "rows", context, map[*ast.Node]bool{rows: true})
	}
	declaration := requestwebhook.InitializedVariable(outer)
	if declaration == nil {
		return ""
	}
	return variableUseForDeclaration(declaration, "tuple", context, map[*ast.Node]bool{declaration: true})
}

// In em.find(...).then((rows) => res.json(rows)), the callback receives the read result.
func promiseCallbackUse(outer *ast.Node, context *rule.Context) readOnlyUse {
	access := tsx.Parent(outer)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != outer || access.Name().Text() != "then" {
		return ""
	}
	call := tsx.Parent(access)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
		return ""
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return ""
	}
	callback := ast.SkipOuterExpressions(tsx.Unreparse(arguments[0]), ast.OEKAll)
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return ""
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return ""
	}
	parameter := parameters[0]
	return variableUseForDeclaration(parameter, "rows", context, map[*ast.Node]bool{parameter: true})
}

// An inline member read, a .map projection, or a member chain the response serializes.
func memberUse(outer *ast.Node, context *rule.Context) readOnlyUse {
	access := tsx.Parent(outer)
	if access == nil || (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) ||
		tsx.Unreparse(access.Expression()) != outer || !requestwebhook.IsSafeMemberUse(access, true, context.Checker, true) {
		return ""
	}
	direct := directUse(access)
	if direct == returnUse && !returnsFromHandler(access) {
		return ""
	}
	if direct != "" {
		return direct
	}
	use, ok := safeMemberCallUse(access, context, map[*ast.Node]bool{})
	if !ok {
		return ""
	}
	return use
}

func readUseKind(outer *ast.Node, method string, context *rule.Context) readOnlyUse {
	direct := directUse(outer)
	if direct == returnUse && !returnsFromHandler(outer) {
		return ""
	}
	if direct != "" {
		return direct
	}
	if method == "findAndCount" {
		return findAndCountUse(outer, context)
	}
	if storedUse := variableUse(outer, context); storedUse != "" {
		return storedUse
	}
	if callbackUse := promiseCallbackUse(outer, context); callbackUse != "" {
		return callbackUse
	}
	return memberUse(outer, context)
}

func checkMikroOrmIdentityMap(call *ast.Node, context *rule.Context) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) {
		return
	}
	method := callee.Name().Text()
	optionsIndex, known := optionsIndexByMethod[method]
	arguments := tsx.Arguments(call)
	if !known || len(arguments) > optionsIndex+1 {
		return
	}
	if len(arguments) > optionsIndex && !canBypassIdentityMap(tsx.Unreparse(arguments[optionsIndex])) {
		return
	}
	if !isEntityManager(tsx.Unreparse(callee.Expression()), context) {
		return
	}
	if readUseKind(awaitedResult(call), method, context) == "" {
		return
	}
	context.Report(call, ruleID, "MikroORM `em."+method+"()` result is only returned or serialized, yet every entity it loads is registered in the identity map and tracked for changes. Pass `"+bypassOption+": true` in the options for a read-only result.", "", nil)
}
