package requestnode2

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func nestDecorator(node *ast.Node, name string, typeChecker *checker.Checker) *ast.Node {
	call := decoratorCall(node, name)
	if call != nil {
		binding := coresyntaxast.ResolveImportedBinding(call.Expression(), typeChecker, nil)
		if binding != nil && binding.Module == "@nestjs/graphql" && binding.Exported != nil && *binding.Exported == name {
			return call
		}
	}
	return nil
}

func declaresParentList(owner, parent *ast.Node, typeChecker *checker.Checker) bool {
	model := modelSymbol(decoratorResult(nestDecorator(owner, "Resolver", typeChecker)), typeChecker)
	if model == nil || typeChecker.GetTypeAtLocation(parent).Symbol() != model {
		return false
	}
	for _, member := range owner.Members() {
		if !ast.IsMethodDeclaration(member) || member.Body() == nil {
			continue
		}
		result := decoratorResult(nestDecorator(member, "Query", typeChecker))
		if result != nil && ast.IsArrayLiteralExpression(result) && len(result.Elements()) == 1 &&
			modelSymbol(result.Elements()[0], typeChecker) == model {
			return true
		}
	}
	return false
}

// delegatedResolverQuery already excludes services that use DataLoader.
// Require a straight path from a parent property to a service's first awaited
// read. A cache hit, branch or deferred function can avoid a per-parent query.
func confirmedListRead(resolver, call *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	if !ast.IsMethodDeclaration(resolver) || !ast.IsClassDeclaration(tsx.Parent(resolver)) ||
		nestDecorator(resolver, "ResolveField", typeChecker) == nil || len(tsx.Arguments(call)) != 1 ||
		ast.IsOptionalChain(call) || usesDataLoader(resolver.Body()) {
		return false
	}
	statements := tsx.Statements(resolver.Body())
	key := tsx.Arguments(call)[0]
	if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() != call ||
		!ast.IsPropertyAccessExpression(key) || !ast.IsIdentifier(key.Expression()) || ast.IsOptionalChain(key) ||
		typeChecker.GetTypeAtLocation(key).Flags()&(checker.TypeFlagsStringLike|checker.TypeFlagsNumberLike) == 0 {
		return false
	}
	parent := typeChecker.GetSymbolAtLocation(key.Expression())
	if parent == nil || len(parent.Declarations) != 1 || !ast.IsParameterDeclaration(parent.Declarations[0]) ||
		tsx.Parent(parent.Declarations[0]) != resolver || nestDecorator(parent.Declarations[0], "Parent", typeChecker) == nil ||
		!declaresParentList(tsx.Parent(resolver), key.Expression(), typeChecker) {
		return false
	}
	method := ormormloop.SignatureDeclaration(call, typeChecker)
	if !ormormloop.IsProjectFunction(method) || !ast.IsMethodDeclaration(method) ||
		!coresyntaxast.IsAsyncFunction(method) || len(perfanalysis.DecoratorsOf(method)) != 0 ||
		len(tsx.Parameters(method)) != 1 {
		return false
	}
	parameter := tsx.Parameters(method)[0]
	if !ast.IsIdentifier(parameter.Name()) || parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	body := tsx.Statements(method.Body())
	if len(body) == 0 {
		return false
	}
	first := body[0]
	if ast.IsVariableStatement(first) {
		declarations := first.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) != 1 || !ast.IsIdentifier(declarations[0].Name()) {
			return false
		}
		first = declarations[0].Initializer()
	} else if ast.IsReturnStatement(first) {
		first = first.Expression()
	}
	return first != nil && ast.IsAwaitExpression(first) && prismaListRead(first.Expression(), parameter.Name(), context)
}

// Prisma can batch findUnique calls in one tick. Only confirm findMany
// with an unambiguous selector that uses the forwarded argument directly.
func prismaListRead(call, parameter *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || len(tsx.Arguments(call)) != 1 {
		return false
	}
	access := call.Expression()
	options := tsx.Arguments(call)[0]
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "findMany" ||
		!ast.IsObjectLiteralExpression(options) || len(options.Properties()) != 1 {
		return false
	}
	where := literalMemberSource(options, "where")
	if where == nil || !ast.IsObjectLiteralExpression(where) || len(where.Properties()) != 1 {
		return false
	}
	property := where.Properties()[0]
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return false
	}
	name, known := propertyText(property.Name())
	value := literalMemberSource(where, name)
	typeChecker := context.Checker
	symbol := requestsql.ValueSymbol(parameter, typeChecker)
	if !known || value == nil || !ast.IsIdentifier(value) || symbol == nil || requestsql.ValueSymbol(value, typeChecker) != symbol {
		return false
	}
	delegate := access.Expression()
	if !ast.IsPropertyAccessExpression(delegate) {
		return false
	}
	if method := typeChecker.GetSymbolAtLocation(access.Name()); method != nil && len(method.Declarations) > 0 {
		model, _ := ormprisma.PrismaModelName(context.FS(), access.Name(), typeChecker)
		return model != ""
	}
	// PrismaModelName can infer a name from an imported client alone. Without
	// generated types require the owning package to actually declare the model.
	if typeChecker.GetSymbolAtLocation(delegate.Name()) != nil ||
		!ormprisma.PackageSchemaDelegates(context.FS(), ast.GetSourceFileOfNode(call).FileName()).Has(delegate.Name().Text()) {
		return false
	}
	client := delegate.Expression()
	if perfanalysis.PrismaClientReceiver(context.FS(), client, typeChecker) {
		return true
	}
	owner := typeChecker.GetTypeAtLocation(client).Symbol()
	if owner == nil || len(owner.Declarations) != 1 || !ast.IsClassDeclaration(owner.Declarations[0]) {
		return false
	}
	base := ast.GetClassExtendsHeritageElement(owner.Declarations[0])
	if base == nil {
		return false
	}
	imported := coresyntaxast.ResolveImportedBinding(base.Expression(), typeChecker, nil)
	return imported != nil && imported.Exported != nil && *imported.Exported == "PrismaClient" &&
		(imported.Module == "@prisma/client" || strings.HasSuffix(imported.Module, "/generated/prisma/client"))
}
