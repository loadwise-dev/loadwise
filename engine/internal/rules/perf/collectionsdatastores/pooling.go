// Port of lib/performance/datastores/pooling.ts.
package collectionsdatastores

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/rel/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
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
		// drivers is only searched, so its map order cannot reach a finding.
		for name := range drivers {
			for _, quote := range []string{"'", "\"", "`"} {
				if strings.Contains(text, quote+name+quote) {
					return true
				}
			}
		}
		return strings.Contains(text, "\\") && containsDriverLiteral(context.File.AsNode())
	})
}

func requestHandlerOwner(node *ast.Node, context *rule.Context) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsPropertyDeclaration(current) {
			return nil
		}
		if !ast.IsFunctionLike(current) {
			continue
		}
		if !ast.IsArrowFunction(current) && !ast.IsFunctionExpression(current) {
			return nil
		}
		if ast.IsFunctionExpression(current) && current.BodyData().AsteriskToken != nil {
			return nil
		}
		handler := sharedmisc.OutermostExpression(current)
		registration := tsx.Parent(handler)
		if !ast.IsCallExpression(registration) {
			return nil
		}
		registrationArguments := arguments(registration)
		if len(registrationArguments) == 0 || registrationArguments[len(registrationArguments)-1] != handler {
			return nil
		}
		callee := sharedmisc.UnwrapExpression(expressionOf(registration))
		imported := coresyntaxast.ImportedMember(callee, context.Checker)
		if imported != nil && imported.Exported != nil && *imported.Exported == "createServer" && httpModules[imported.Module] && len(registrationArguments) <= 2 {
			return current
		}
		if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
			return nil
		}
		method, hasMethod := coresyntaxast.StaticMemberName(callee)
		if !hasMethod || !routeMethods[method] || len(registrationArguments) < 2 {
			return nil
		}
		router := expressionOf(callee)
		if isPackageType(
			context,
			router,
			[]string{"@types/express", "@types/express-serve-static-core", "express-serve-static-core"},
			[]string{"Express", "Application", "Router", "IRouter"},
		) ||
			isPackageType(context, router, []string{"fastify"}, []string{"FastifyInstance"}) {
			return current
		}
		return nil
	}
	return nil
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
		declaration := valueDeclarationOf(resolvedSymbol(current, typeChecker))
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
	return valueDeclarationOf(resolvedSymbol(current, typeChecker))
}

// valueDeclarationOf is `symbol?.valueDeclaration`.
func valueDeclarationOf(symbol *ast.Symbol) *ast.Node {
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

// An imported binding has no value declaration of its own; follow it to the exporting module.
func resolvedSymbol(identifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return typeChecker.GetAliasedSymbol(symbol)
	}
	return symbol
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
	if len(arguments(query)) == 0 || ast.IsOptionalChain(query) {
		return
	}
	client := sharedmisc.UnwrapExpression(expressionOf(callee))
	if !ast.IsAwaitExpression(client) {
		return
	}
	connect := sharedmisc.UnwrapExpression(expressionOf(client))
	if !ast.IsCallExpression(connect) ||
		len(arguments(connect)) != 0 ||
		!ast.IsPropertyAccessExpression(expressionOf(connect)) ||
		expressionOf(connect).Name().Text() != "connect" ||
		ast.IsOptionalChain(connect) {
		return
	}
	pg := pgDriver.declarations
	if !isPackageType(context, expressionOf(expressionOf(connect)), pg, []string{"Pool"}) ||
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
	target := expressionOf(node)
	if !ast.IsNewExpression(node) && ast.IsPropertyAccessExpression(target) {
		if target.Name().Text() == "query" {
			checkLostCheckout(node, target, context)
		}
		if !creationMethods[target.Name().Text()] {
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
	context.Report(
		node,
		"pool-created-per-request-or-item",
		created.module+"."+created.name+" creates a new client or pool on a repeated path, paying connection setup each time and risking connection exhaustion. Create it once at module scope and reuse it; close it at shutdown.",
		"",
		nil,
	)
}
