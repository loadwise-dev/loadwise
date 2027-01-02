package collectionsdatastores

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var httpModules = map[string]bool{"http": true, "https": true, "node:http": true, "node:https": true}
var routeMethods = map[string]bool{"get": true, "post": true, "put": true, "patch": true, "delete": true, "head": true, "options": true, "all": true}
var driverFiles = rule.NewKey[bool](unitID + ".driverFiles")

func cachingOperators() []ast.Kind {
	return []ast.Kind{
		ast.KindQuestionQuestionEqualsToken,
		ast.KindBarBarEqualsToken,
		ast.KindQuestionQuestionToken,
		ast.KindBarBarToken,
	}
}

func containsDriverLiteral(node *ast.Node) bool {
	if ast.IsStringLiteralLike(node) && drivers[node.Text()] != nil {
		return true
	}
	return tsx.ForEachChildUntil(node, containsDriverLiteral)
}

// Escapes can hide a driver from the raw text search, so also check cooked literals in those files.
func mayLoadDriver(context *rule.Context) bool {
	return driverFiles.InFile(context, func() bool {
		text := context.Text
		if strings.Contains(text, "PrismaClient") {
			return true
		}
		// drivers is only searched, so its map order cannot reach a finding.
		for name := range drivers {
			// Most files have no driver. Avoid three quoted searches for an absent name.
			if !strings.Contains(text, name) {
				continue
			}
			for _, quote := range []string{"'", "\"", "`"} {
				if strings.Contains(text, quote+name+quote) {
					return true
				}
			}
		}
		return strings.Contains(text, "\\") && containsDriverLiteral(context.File.AsNode())
	})
}

func nestRouteOwner(method *ast.Node, typeChecker *checker.Checker) *ast.Node {
	for _, decorator := range perfanalysis.DecoratorsOf(method) {
		call := perfanalysis.DecoratorCall(decorator)
		if call == nil {
			continue
		}
		member := coresyntaxast.ImportedMember(call.Callee, typeChecker)
		if member != nil && member.Module == "@nestjs/common" && member.Exported != nil &&
			routeMethods[strings.ToLower(*member.Exported)] {
			return method
		}
	}
	return nil
}

func requestHandlerOwner(node *ast.Node, context *rule.Context) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsPropertyDeclaration(current) {
			return nil
		}
		if !ast.IsFunctionLike(current) {
			continue
		}
		if ast.IsMethodDeclaration(current) {
			return nestRouteOwner(current, context.Checker)
		}
		if (!ast.IsArrowFunction(current) && !ast.IsFunctionExpression(current) && !ast.IsFunctionDeclaration(current)) ||
			current.BodyData().AsteriskToken != nil {
			return nil
		}
		handler := sharedmisc.OutermostExpression(current)
		if registeredRequestHandler(handler, context) {
			return current
		}
		declaration := current
		if ast.IsVariableDeclaration(handler.Parent) && coresyntaxast.IsImmutableVariable(handler.Parent) {
			declaration = handler.Parent
		} else if !ast.IsFunctionDeclaration(current) {
			return nil
		}
		name := declaration.Name()
		if name == nil || !ast.IsIdentifier(name) {
			return nil
		}
		if nextRouteExport(declaration, name.Text(), context.FileName()) {
			return current
		}
		for _, reference := range coresyntaxast.ReferencesOf(name, context.File.AsNode(), context.Checker) {
			if registeredRequestHandler(sharedmisc.OutermostExpression(reference), context) {
				return current
			}
		}
		return nil
	}
	return nil
}

func nextRouteExport(declaration *ast.Node, name, path string) bool {
	if !strings.Contains(path, "/app/") || !(strings.HasSuffix(path, "/route.ts") || strings.HasSuffix(path, "/route.js")) {
		return false
	}
	switch name {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return ast.GetCombinedModifierFlags(declaration)&(ast.ModifierFlagsExport|ast.ModifierFlagsDefault) == ast.ModifierFlagsExport
	}
	return false
}

func registeredRequestHandler(handler *ast.Node, context *rule.Context) bool {
	registration := tsx.Parent(handler)
	if !ast.IsCallExpression(registration) {
		return false
	}
	registrationArguments := astkit.Arguments(registration)
	if len(registrationArguments) == 0 || registrationArguments[len(registrationArguments)-1] != handler {
		return false
	}
	callee := sharedmisc.UnwrapExpression(expressionOf(registration))
	imported := coresyntaxast.ImportedMember(callee, context.Checker)
	if imported != nil && imported.Exported != nil && *imported.Exported == "createServer" && httpModules[imported.Module] && len(registrationArguments) <= 2 {
		return true
	}
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	method, hasMethod := coresyntaxast.StaticMemberName(callee)
	if !hasMethod || !routeMethods[method] || len(registrationArguments) < 2 {
		return false
	}
	router := expressionOf(callee)
	return isPackageType(
		context,
		router,
		[]string{"@types/express", "@types/express-serve-static-core", "express-serve-static-core"},
		[]string{"Express", "Application", "Router", "IRouter"},
	) ||
		isPackageType(context, router, []string{"fastify"}, []string{"FastifyInstance"}) ||
		isPackageType(context, router, []string{"hono"}, []string{"Hono", "HonoBase"})
}

func guardsSharedBinding(
	guard *ast.Node,
	destination *ast.Node,
	owner model.RepeatOwner,
	typeChecker *checker.Checker,
) bool {
	if !ast.IsIdentifier(destination) || !ast.IsBinaryExpression(guard) {
		return false
	}
	binary := guard.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsEqualsToken && binary.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return false
	}
	left := sharedmisc.UnwrapExpression(binary.Left)
	right := sharedmisc.UnwrapExpression(binary.Right)
	leftIsRead := ast.IsIdentifier(left) && left.Text() == destination.Text()
	read, sentinel := right, left
	if leftIsRead {
		read, sentinel = left, right
	}
	if !ast.IsIdentifier(read) || read.Text() != destination.Text() {
		return false
	}
	if sentinel.Kind != ast.KindNullKeyword &&
		!(ast.IsIdentifier(sentinel) &&
			sentinel.Text() == "undefined" &&
			typeChecker.GetTypeAtLocation(sentinel).Flags()&checker.TypeFlagsUndefined != 0) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(destination)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration != nil &&
		symbol == typeChecker.GetSymbolAtLocation(read) &&
		(ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(owner) ||
			declaration.Pos() < owner.Pos() ||
			declaration.End() > owner.End())
}

func isOutsideOwner(node *ast.Node, owner model.RepeatOwner) bool {
	return ast.GetSourceFileOfNode(node) != ast.GetSourceFileOfNode(owner) || node.Pos() < owner.Pos() || node.End() > owner.End()
}

func isPersistentTarget(target *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(target) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(target); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		return declaration != nil && isOutsideOwner(declaration, owner)
	}
	root := target
	for ast.IsPropertyAccessExpression(root) || ast.IsElementAccessExpression(root) {
		root = sharedmisc.UnwrapExpression(expressionOf(root))
	}
	if root.Kind == ast.KindThisKeyword {
		thisOwner := thisBindingOwner(target)
		return thisOwner != nil && isOutsideOwner(thisOwner, owner)
	}
	if ast.IsIdentifier(root) {
		declaration := aliasedDeclaration(root, typeChecker)
		return declaration != nil && isOutsideOwner(declaration, owner)
	}
	return false
}

// An object literal only binds `this` for its methods and accessors, not for property initializers.
func thisBindingOwner(target *ast.Node) *ast.Node {
	for child, current := target, tsx.Parent(target); current != nil; child, current = current, tsx.Parent(current) {
		if ast.IsClassLike(current) {
			return current
		}
		if ast.IsObjectLiteralExpression(current) && ast.IsFunctionLike(child) && !ast.IsArrowFunction(child) {
			return current
		}
	}
	return nil
}

// Follows `const alias = other` chains so a loop-local alias of shared storage is still shared.
func aliasedDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := identifier
	for depth := 0; depth < 8; depth++ {
		declaration := valueDeclarationOf(collections.ResolvedSymbol(current, typeChecker))
		if declaration == nil ||
			!ast.IsVariableDeclaration(declaration) ||
			tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 ||
			declaration.Initializer() == nil {
			return declaration
		}
		initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
		if !ast.IsIdentifier(initializer) {
			return declaration
		}
		current = initializer
	}
	return valueDeclarationOf(collections.ResolvedSymbol(current, typeChecker))
}

// valueDeclarationOf is `symbol?.valueDeclaration`.
func valueDeclarationOf(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

func cachedInitialization(node *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	var destination *ast.Node
	for child, parent := node, tsx.Parent(node); parent != nil && parent != owner; child, parent = parent, tsx.Parent(parent) {
		if ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Right) == child {
			operator := parent.AsBinaryExpression().OperatorToken.Kind
			if containsKind(cachingOperators(), operator) && isPersistentTarget(sharedmisc.UnwrapExpression(parent.AsBinaryExpression().Left), owner, typeChecker) {
				return true
			}
			if operator == ast.KindEqualsToken {
				destination = sharedmisc.UnwrapExpression(parent.AsBinaryExpression().Left)
			}
		}
		if destination != nil && ast.IsIfStatement(parent) && parent.AsIfStatement().ThenStatement == child {
			guard := sharedmisc.UnwrapExpression(expressionOf(parent))
			if ast.IsPrefixUnaryExpression(guard) &&
				guard.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
				nodeText(sharedmisc.UnwrapExpression(tsx.Unreparse(guard.AsPrefixUnaryExpression().Operand))) == nodeText(destination) &&
				isPersistentTarget(destination, owner, typeChecker) {
				return true
			}
			if guardsSharedBinding(guard, destination, owner, typeChecker) {
				return true
			}
		}
	}
	return false
}

// containsKind is `kinds.includes(kind)`.
func containsKind(kinds []ast.Kind, kind ast.Kind) bool {
	for _, candidate := range kinds {
		if candidate == kind {
			return true
		}
	}
	return false
}

func verifiedDriver(target *ast.Node, driver *driverSpec, typeChecker *checker.Checker) bool {
	if driver == drivers["@prisma/client"] {
		declaration := aliasedDeclaration(target, typeChecker)
		if declaration != nil && ormprisma.IsGeneratedPrismaFile(ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	typ := typeChecker.GetTypeAtLocation(target)
	candidates := []*checker.Type{typ}
	if typ.Flags()&checker.TypeFlagsIntersection != 0 {
		candidates = typ.Types()
	}
	for _, candidate := range candidates {
		symbol := candidate.Symbol()
		if symbol == nil {
			continue
		}
		for _, declaration := range symbol.Declarations {
			if _, found := requestnode.DeclaringPackageFolder(declaration, driver.declarations); found {
				return true
			}
		}
	}
	return false
}

func checkLostCheckout(query *ast.Node, callee *ast.Node, context *rule.Context) {
	if len(astkit.Arguments(query)) == 0 || ast.IsOptionalChain(query) || ast.IsOptionalChain(callee) {
		return
	}
	client := sharedmisc.UnwrapExpression(expressionOf(callee))
	if !ast.IsAwaitExpression(client) {
		return
	}
	connect := sharedmisc.UnwrapExpression(expressionOf(client))
	if !ast.IsCallExpression(connect) || len(astkit.Arguments(connect)) != 0 || ast.IsOptionalChain(connect) {
		return
	}
	method := skipOuterExpressions(connect.Expression())
	if key := postgresMemberName(method); key == nil || key.Text() != "connect" || ast.IsOptionalChain(method) {
		return
	}
	pg := pgDriver.declarations
	if !isPackageType(context, expressionOf(method), pg, []string{"Pool"}) ||
		!isPackageType(context, client, pg, []string{"PoolClient"}) {
		return
	}
	advice := "Keep the checked-out client for the operation and any session cleanup. Release it in finally after cleanup, or discard it if cleanup fails."
	if coreresource.IsSessionIndependentCheckoutQuery(query) {
		advice = "Call `pool.query()` so the pool manages the checkout."
	}
	context.Report(
		connect,
		"pg-unreleased-checkout",
		"This checkout discards the client after query(), so it cannot be released and leaks a pooled connection. "+advice,
		"",
		nil,
	)
}

func CheckPoolCreation(node *ast.Node, context *rule.Context) {
	if !ast.IsNewExpression(node) {
		target := skipOuterExpressions(node.Expression())
		if name := postgresMemberName(target); name != nil && name.Text() == "query" {
			checkLostCheckout(node, target, context)
			return
		}
		if ast.IsPropertyAccessExpression(target) && !creationMethods[target.Name().Text()] {
			return
		}
	}
	if !mayLoadDriver(context) {
		return
	}
	created := driverCreation(node, context.Checker)
	if created == nil {
		return
	}
	owner := collections.FindRepeatOwner(node, context.Checker)
	if owner == nil {
		owner = requestHandlerOwner(node, context)
	}
	if owner == nil ||
		cachedInitialization(node, owner, context.Checker) ||
		!verifiedDriver(sharedmisc.UnwrapExpression(created.creator), created.driver, context.Checker) {
		return
	}
	var details *rule.Object
	if created.driver.factory && strings.HasPrefix(created.module, "@prisma/orm-") {
		details = rule.NewObject().Set("prismaVersion", 8)
	}
	context.Report(
		node,
		"pool-created-per-request-or-item",
		created.module+"."+created.name+" creates a new client or pool on a repeated path, paying connection setup each time and risking connection exhaustion. Create it once at module scope and reuse it; close it at shutdown.",
		"",
		details,
	)
}
