// Port of lib/performance/request/graphql-list-lookups.ts.
package requestnode2

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"

	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormormloop"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const maxServiceHops = 3

var listModelsByProgram = rule.NewKey[map[*ast.Symbol]bool](unitID + ".listModelsByProgram")

func decoratorCall(node *ast.Node, names ...string) *ast.Node {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return nil
	}
	for _, modifier := range modifiers.Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		call := tsx.Unreparse(modifier.Expression())
		if !ast.IsCallExpression(call) {
			continue
		}
		expression := tsx.Unreparse(call.Expression())
		if !ast.IsIdentifier(expression) {
			continue
		}
		for _, name := range names {
			if expression.Text() == name {
				return call
			}
		}
	}
	return nil
}

func decoratorResult(call *ast.Node) *ast.Node {
	if call == nil || len(tsx.Arguments(call)) == 0 {
		return nil
	}
	callback := tsx.Unreparse(tsx.Arguments(call)[0])
	if !ast.IsArrowFunction(callback) || ast.IsBlock(callback.Body()) {
		return nil
	}
	return sharedmisc.UnwrapExpression(tsx.Unreparse(callback.Body()))
}

func modelSymbol(expression *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if expression == nil || !ast.IsIdentifier(expression) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol
}

func declaredListModels(file *ast.SourceFile, typeChecker *checker.Checker) []*ast.Symbol {
	if file.IsDeclarationFile || !strings.Contains(file.Text(), "Resolver") {
		return nil
	}
	var models []*ast.Symbol
	for _, statement := range tsx.Statements(file.AsNode()) {
		if !ast.IsClassDeclaration(statement) || decoratorCall(statement, "Resolver") == nil {
			continue
		}
		for _, member := range statement.Members() {
			if !ast.IsMethodDeclaration(member) {
				continue
			}
			result := decoratorResult(decoratorCall(member, "Query", "ResolveField", "ResolveProperty"))
			if result == nil || !ast.IsArrayLiteralExpression(result) || len(result.Elements()) != 1 {
				continue
			}
			model := modelSymbol(sharedmisc.UnwrapExpression(tsx.Unreparse(result.Elements()[0])), typeChecker)
			if model != nil {
				models = append(models, model)
			}
		}
	}
	return models
}

var nodeModulesFolder = jsre.MustCompile(`[\\/]node_modules[\\/]`, "i")

// toolingSourceFiles is `program.getToolingSourceFiles()` of the native adapter: the source inputs outside
// node_modules.
func toolingSourceFiles(files []*ast.SourceFile) []*ast.SourceFile {
	var sources []*ast.SourceFile
	for _, file := range files {
		if coresyntaxast.IsSourceInput(file.FileName()) && !nodeModulesFolder.Test(file.FileName()) {
			sources = append(sources, file)
		}
	}
	return sources
}

func listParent(resolver *ast.Node, context *rule.Context) bool {
	if !ast.IsMethodDeclaration(resolver) || !ast.IsClassLike(tsx.Parent(resolver)) {
		return false
	}
	model := modelSymbol(decoratorResult(decoratorCall(tsx.Parent(resolver), "Resolver")), context.Checker)
	if model == nil {
		return false
	}
	if context.Program == nil || context.Program.TS == nil {
		for _, declared := range declaredListModels(ast.GetSourceFileOfNode(resolver), context.Checker) {
			if declared == model {
				return true
			}
		}
		return false
	}
	listModels := listModelsByProgram.InProgram(context.Program, func() map[*ast.Symbol]bool {
		models := map[*ast.Symbol]bool{}
		for _, file := range toolingSourceFiles(context.Program.TS.SourceFiles()) {
			for _, declared := range declaredListModels(file, context.Checker) {
				models[declared] = true
			}
		}
		return models
	})
	return listModels[model]
}

func propertyText(node *ast.Node) (string, bool) {
	if ast.IsIdentifier(node) || ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node) {
		return node.Text(), true
	}
	return "", false
}

// An element-access key is an expression: a bare identifier names a value, not a property.
func elementKeyText(key *ast.Node, typeChecker *checker.Checker) (string, bool) {
	expression := sharedmisc.UnwrapExpression(key)
	if !ast.IsIdentifier(expression) {
		return propertyText(expression)
	}
	source := requestsql.ConstSource(expression, typeChecker)
	if source != nil && (ast.IsStringLiteralLike(source) || ast.IsNumericLiteral(source)) {
		return source.Text(), true
	}
	return "", false
}

func constBindingSource(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := requestsql.ValueSymbol(identifier, typeChecker)
	source := requestsql.ConstSource(identifier, typeChecker)
	if source == nil || symbol == nil || len(symbol.Declarations) == 0 || !ast.IsBindingElement(symbol.Declarations[0]) || !ast.IsObjectLiteralExpression(source) {
		return source
	}
	declaration := symbol.Declarations[0]
	keyName, ok := propertyText(declaration.PropertyNameOrName())
	if !ok {
		return nil
	}
	properties := source.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsSpreadAssignment(property) {
			return nil
		}
		if ast.IsPropertyAssignment(property) {
			if ast.IsComputedPropertyName(property.Name()) {
				return nil
			}
			if name, known := propertyText(property.Name()); known && name == keyName {
				return sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
			}
			continue
		}
		if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() == keyName {
			return property.Name()
		}
		if ast.IsMethodDeclaration(property) || ast.IsGetAccessorDeclaration(property) || ast.IsSetAccessorDeclaration(property) {
			if name, known := propertyText(property.Name()); known && name == keyName {
				return nil
			}
		}
	}
	return sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
}

// A member write can replace the value the initializer supplied.
func hasMemberWrite(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := requestsql.ValueSymbol(identifier, typeChecker)
	scope := tsx.FindAncestor(identifier, ast.IsFunctionLike)
	if scope == nil {
		scope = ast.GetSourceFileOfNode(identifier).AsNode()
	}
	return symbol != nil && taintpath.IsReassigned(scope, symbol, typeChecker, true, nil)
}

// Provenance is tracked per value, so a container's members cannot be told apart.
func isContainerArgument(argument *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(argument)
	if ast.IsObjectLiteralExpression(value) || ast.IsArrayLiteralExpression(value) {
		return true
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	source := constBindingSource(value, typeChecker)
	return source != nil && (ast.IsObjectLiteralExpression(source) || ast.IsArrayLiteralExpression(source))
}

// The expression a literal supplies for one key, or undefined when the key cannot be settled.
func literalMemberSource(literal *ast.Node, keyName string) *ast.Node {
	properties := literal.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsSpreadAssignment(property) {
			return nil
		}
		if ast.IsShorthandPropertyAssignment(property) {
			if property.Name().Text() == keyName {
				return property.Name()
			}
			continue
		}
		if ast.IsComputedPropertyName(property.Name()) {
			return nil
		}
		if name, known := propertyText(property.Name()); !known || name != keyName {
			continue
		}
		if ast.IsPropertyAssignment(property) {
			return sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		}
		return nil
	}
	return nil
}

// Reading one member of a constant object depends only on that member's initializer.
func memberReadDependsOnSymbols(access *ast.Node, symbols map[*ast.Symbol]bool, typeChecker *checker.Checker, depth int) (bool, bool) {
	base := sharedmisc.UnwrapExpression(tsx.Unreparse(access.Expression()))
	if !ast.IsIdentifier(base) {
		return false, false
	}
	symbol := requestsql.ValueSymbol(base, typeChecker)
	if symbol == nil || symbols[symbol] || depth >= requestsql.MAX_SOURCE_DEPTH {
		return false, false
	}
	source := constBindingSource(base, typeChecker)
	if source == nil || !ast.IsObjectLiteralExpression(source) {
		return false, false
	}
	if hasMemberWrite(base, typeChecker) {
		return false, true
	}
	var keyName string
	var known bool
	if ast.IsPropertyAccessExpression(access) {
		keyName, known = propertyText(access.Name())
	} else {
		key := tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)
		keyName, known = elementKeyText(key, typeChecker)
		// An unresolved element key may select any member, so only the key itself can carry the parent.
		if !known {
			return dependsOnSymbols(key, symbols, typeChecker, depth+1), true
		}
	}
	if !known {
		return false, true
	}
	member := literalMemberSource(source, keyName)
	return member != nil && dependsOnSymbols(member, symbols, typeChecker, depth+1), true
}

// A project function's result carries the key only when a return expression reads a parameter fed by it.
func callResultDependsOnSymbols(call *ast.Node, symbols map[*ast.Symbol]bool, typeChecker *checker.Checker, depth int) (bool, bool) {
	declaration := ormormloop.SignatureDeclaration(call, typeChecker)
	if !ormormloop.IsProjectFunction(declaration) || depth >= requestsql.MAX_SOURCE_DEPTH {
		return false, false
	}
	arguments := tsx.Arguments(call)
	for _, argument := range arguments {
		if ast.IsSpreadElement(tsx.Unreparse(argument)) {
			return false, false
		}
	}
	fed := map[*ast.Symbol]bool{}
	for index, parameter := range tsx.Parameters(declaration) {
		if index >= len(arguments) || parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) {
			continue
		}
		symbol := requestsql.ValueSymbol(parameter.Name(), typeChecker)
		if symbol != nil && dependsOnSymbols(tsx.Unreparse(arguments[index]), symbols, typeChecker, depth+1) {
			fed[symbol] = true
		}
	}
	if len(fed) == 0 {
		return false, true
	}
	body := tsx.Unreparse(declaration.Body())
	if !ast.IsBlock(body) {
		return dependsOnSymbols(body, fed, typeChecker, depth+1), true
	}
	return requestsql.ContainsMatchingNode(body, func(node *ast.Node) bool {
		return ast.IsReturnStatement(node) && node.Expression() != nil && dependsOnSymbols(tsx.Unreparse(node.Expression()), fed, typeChecker, depth+1)
	}, true), true
}

func dependsOnSymbols(root *ast.Node, symbols map[*ast.Symbol]bool, typeChecker *checker.Checker, depth int) bool {
	if ast.IsFunctionLike(root) || ast.IsTypeNode(root) {
		return false
	}
	if ast.IsIdentifier(root) {
		symbol := requestsql.ValueSymbol(root, typeChecker)
		if symbol != nil && symbols[symbol] {
			return true
		}
		if depth >= requestsql.MAX_SOURCE_DEPTH {
			return false
		}
		source := constBindingSource(root, typeChecker)
		if source != nil && ast.IsObjectLiteralExpression(source) && hasMemberWrite(root, typeChecker) {
			return false
		}
		return source != nil && dependsOnSymbols(source, symbols, typeChecker, depth+1)
	}
	if ast.IsPropertyAccessExpression(root) || ast.IsElementAccessExpression(root) {
		if member, known := memberReadDependsOnSymbols(root, symbols, typeChecker, depth); known {
			return member
		}
	}
	if ast.IsCallExpression(root) {
		if result, known := callResultDependsOnSymbols(root, symbols, typeChecker, depth); known {
			return result
		}
	}
	return tsx.ForEachChildUntil(root, func(child *ast.Node) bool {
		return dependsOnSymbols(child, symbols, typeChecker, depth)
	})
}

func isClientQuery(call, declaration *ast.Node, context *rule.Context) bool {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if coresyntaxast.IsUnshadowedGlobal(callee, "fetch", context.Checker) {
		return true
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	name := callee.Name()
	family := ""
	if declaration != nil {
		family, _ = ormormloop.OperationFamilyWithFileSystem(context.FS(), name.Text(), declaration)
	}
	if family == "prisma" {
		return ormprisma.ConsumesPrismaQuery(call, context.Checker)
	}
	if model, _ := ormprisma.PrismaModelName(context.FS(), name, context.Checker); model != "" {
		return ormprisma.ConsumesPrismaQuery(call, context.Checker)
	}
	if family != "" && family != "queue" {
		return true
	}
	switch name.Text() {
	case "get", "request", "fetch":
		httpClients := []string{"@nestjs/axios", "axios", "got", "ky", "undici", "node-fetch"}
		return isPackageType(context, tsx.Unreparse(callee.Expression()), httpClients, nil)
	}
	return false
}

type serviceTraversal struct {
	context        *rule.Context
	usesDataLoader func(*ast.Node) bool
}

func forwardsKeyToQuery(call *ast.Node, symbols map[*ast.Symbol]bool, traversal serviceTraversal, remaining int) bool {
	context := traversal.context
	typeChecker := context.Checker
	arguments := tsx.Arguments(call)
	for _, argument := range arguments {
		if ast.IsSpreadElement(tsx.Unreparse(argument)) {
			return false
		}
	}
	positions := make([]bool, len(arguments))
	anyForwarded := false
	for index, argument := range arguments {
		positions[index] = dependsOnSymbols(tsx.Unreparse(argument), symbols, typeChecker, 0)
		anyForwarded = anyForwarded || positions[index]
	}
	if !anyForwarded {
		return false
	}
	declaration := ormormloop.SignatureDeclaration(call, typeChecker)
	if !ormormloop.IsProjectFunction(declaration) {
		return isClientQuery(call, declaration, context)
	}
	body := tsx.Unreparse(declaration.Body())
	if remaining == 0 || traversal.usesDataLoader(body) {
		return false
	}
	forwarded := map[*ast.Symbol]bool{}
	for index, parameter := range tsx.Parameters(declaration) {
		if index >= len(positions) || !positions[index] || parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) {
			continue
		}
		if isContainerArgument(tsx.Unreparse(arguments[index]), typeChecker) {
			continue
		}
		symbol := requestsql.ValueSymbol(parameter.Name(), typeChecker)
		if symbol != nil && !taintpath.IsReassigned(body, symbol, typeChecker, false, nil) {
			forwarded[symbol] = true
		}
	}
	return len(forwarded) > 0 && requestsql.ContainsMatchingNode(body, func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && forwardsKeyToQuery(node, forwarded, traversal, remaining-1)
	}, true)
}
