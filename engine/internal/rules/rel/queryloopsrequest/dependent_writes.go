package queryloopsrequest

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/ormpool"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A value of a created row that points at an earlier creation, and the relation field when it is a connect.
type rowDependency struct {
	reference *ast.Node
	relation  *string
}

func transactionUnwrap(expression *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(tsx.Unreparse(expression), ast.OEKAll)
}

func isMethodCall(call *ast.Node) bool {
	return ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression()))
}

func variableStatement(binding *ast.Node) *ast.Node {
	list := tsx.Parent(binding)
	if ast.IsVariableDeclarationList(list) && len(list.AsVariableDeclarationList().Declarations.Nodes) == 1 && ast.IsVariableStatement(tsx.Parent(list)) {
		return tsx.Parent(list)
	}
	return nil
}

func directlyAwaitedStatement(call *ast.Node) *ast.Node {
	awaited := queryloopsquery.AwaitedResult(call)
	if awaited == nil {
		return nil
	}
	expression := sharedmisc.OutermostExpression(awaited)
	parent := tsx.Parent(expression)
	if ast.IsExpressionStatement(parent) || ast.IsReturnStatement(parent) {
		return parent
	}
	if ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == expression {
		return variableStatement(parent)
	}
	return nil
}

func isStatementBlock(node *ast.Node) bool {
	return ast.IsBlock(node) || ast.IsSourceFile(node)
}

func singleConnectKey(value *ast.Node) *ast.Node {
	if !ast.IsObjectLiteralExpression(value) || len(value.Properties()) != 1 {
		return nil
	}
	connect := ormpool.ObjectField(value, "connect")
	if connect == nil || !ast.IsPropertyAssignment(connect) {
		return nil
	}
	object := transactionUnwrap(connect.Initializer())
	if !ast.IsObjectLiteralExpression(object) || len(object.Properties()) != 1 {
		return nil
	}
	key := object.Properties()[0]
	if ast.IsPropertyAssignment(key) && (ast.IsIdentifier(key.Name()) || ast.IsStringLiteral(key.Name())) {
		return tsx.Unreparse(key.Initializer())
	}
	return nil
}

var relationIDSuffix = jsre.MustCompile(`(?:Id|_id)$`, "")

func dependencies(row *ast.Node) []rowDependency {
	if row == nil || !ast.IsObjectLiteralExpression(row) {
		return nil
	}
	seen := make(map[string]bool)
	var references []rowDependency
	for _, property := range row.Properties() {
		if (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)) ||
			(!ast.IsIdentifier(property.Name()) && !ast.IsStringLiteral(property.Name())) || seen[property.Name().Text()] {
			return nil
		}
		name := property.Name().Text()
		seen[name] = true
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		value := transactionUnwrap(property.Initializer())
		connectKey := singleConnectKey(value)
		field := value
		var relation *string
		if connectKey != nil {
			field = transactionUnwrap(connectKey)
			relation = &name
		}
		if !ast.IsPropertyAccessExpression(field) || ast.IsOptionalChain(field) {
			continue
		}
		if connectKey == nil && (!relationIDSuffix.Test(name) || field.Name().Text() != "id") {
			continue
		}
		result := transactionUnwrap(field.Expression())
		if ast.IsIdentifier(result) {
			references = append(references, rowDependency{result, relation})
		}
	}
	return references
}

// Generic create<T> contextualizes some input literals as their own inferred type. Look up the
// generated model input instead. One index serves all delegates in a namespace or file.
var generatedCreateInputs = rule.NewKey[map[*ast.Node]map[string]*ast.Node]("R-rel-query-loops-request.generatedCreateInputs")

func modelInputs(container *ast.Node, program *rule.Program) map[string]*ast.Node {
	cache := generatedCreateInputs.InProgram(program, func() map[*ast.Node]map[string]*ast.Node { return make(map[*ast.Node]map[string]*ast.Node) })
	if known := cache[container]; known != nil {
		return known
	}
	inputs := make(map[string]*ast.Node)
	if ast.IsSourceFile(container) || ast.IsModuleBlock(container) {
		for _, statement := range tsx.Statements(container) {
			if ast.IsTypeAliasDeclaration(statement) && strings.HasSuffix(statement.Name().Text(), "CreateInput") && ast.IsTypeLiteralNode(tsx.DeclaredType(statement)) {
				inputs[statement.Name().Text()] = tsx.DeclaredType(statement)
			}
		}
	}
	cache[container] = inputs
	return inputs
}

func acceptsUniqueSelector(node *ast.Node) bool {
	if node == nil {
		return false
	}
	if ast.IsUnionTypeNode(node) {
		for _, member := range node.AsUnionTypeNode().Types.Nodes {
			if !acceptsUniqueSelector(member) {
				return false
			}
		}
		return true
	}
	if ast.IsArrayTypeNode(node) {
		return acceptsUniqueSelector(node.AsArrayTypeNode().ElementType)
	}
	if !ast.IsTypeReferenceNode(node) {
		return false
	}
	name := node.AsTypeReferenceNode().TypeName
	if ast.IsQualifiedName(name) {
		name = name.AsQualifiedName().Right
	}
	return strings.HasSuffix(name.Text(), "WhereUniqueInput")
}

func hasPropertyName(property *ast.Node, name string) bool {
	propertyName := property.Name()
	return (ast.IsIdentifier(propertyName) || ast.IsStringLiteral(propertyName)) && propertyName.Text() == name
}

func isConnectSelector(member *ast.Node) bool {
	return ast.IsPropertySignatureDeclaration(member) && hasPropertyName(member, "connect") && acceptsUniqueSelector(tsx.DeclaredType(member))
}

func isGeneratedRelation(method *ast.Node, model, field string, context *rule.Context) bool {
	typeChecker := context.Checker
	symbol := typeChecker.GetSymbolAtLocation(method)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	delegate := tsx.Parent(symbol.Declarations[0])
	if delegate == nil {
		return false
	}
	inputs := modelInputs(tsx.Parent(delegate), context.Program)
	for _, inputName := range []string{model + "CreateInput", model + "UncheckedCreateInput"} {
		input := inputs[inputName]
		if input == nil {
			continue
		}
		memberType := signatureType(input, field)
		if memberType == nil {
			continue
		}
		relation := typeChecker.GetTypeAtLocation(memberType).Symbol()
		if relation == nil {
			continue
		}
		if slices.ContainsFunc(relation.Declarations, declaresConnectSelector) {
			return true
		}
	}
	return false
}

// signatureType is the declared type of the first property signature called name.
func signatureType(declaration *ast.Node, name string) *ast.Node {
	for _, property := range declaration.Members() {
		if ast.IsPropertySignatureDeclaration(property) && hasPropertyName(property, name) {
			return tsx.DeclaredType(property)
		}
	}
	return nil
}

// declaresConnectSelector reports whether a generated Prisma type can connect an existing record.
func declaresConnectSelector(declaration *ast.Node) bool {
	if !ormprisma.IsGeneratedPrismaFile(ast.GetSourceFileOfNode(declaration)) ||
		!(ast.IsInterfaceDeclaration(declaration) || ast.IsTypeLiteralNode(declaration) || ast.IsClassLike(declaration)) {
		return false
	}
	return slices.ContainsFunc(declaration.Members(), isConnectSelector)
}

// Follow immutable identifier aliases. A property getter or an arbitrary factory
// can return a different client each time it runs.
func resolveAlias(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := transactionUnwrap(expression)
	visited := make(map[*ast.Symbol]bool)
	for ast.IsIdentifier(current) {
		symbol := typeChecker.GetSymbolAtLocation(current)
		if symbol == nil {
			break
		}
		binding := symbol.ValueDeclaration
		if binding == nil || !ast.IsVariableDeclaration(binding) || binding.Initializer() == nil ||
			tsx.Parent(binding).Flags&ast.NodeFlagsConst == 0 || visited[symbol] {
			break
		}
		initializer := transactionUnwrap(binding.Initializer())
		if !ast.IsIdentifier(initializer) && !ast.IsPropertyAccessExpression(initializer) {
			break
		}
		visited[symbol] = true
		current = initializer
	}
	return current
}

func fullClient(call *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	model := resolveAlias(tsx.Unreparse(call.Expression()).Expression(), typeChecker)
	if !ast.IsPropertyAccessExpression(model) {
		return nil
	}
	root := resolveAlias(model.Expression(), typeChecker)
	if !ast.IsIdentifier(root) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(root)
	if symbol != nil {
		binding := symbol.ValueDeclaration
		if binding != nil && ast.IsVariableDeclaration(binding) && tsx.Parent(binding).Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
	}
	clientType := typeChecker.GetTypeAtLocation(root).Symbol()
	if clientType != nil && clientType.Name == "PrismaClient" {
		for _, declaration := range clientType.Declarations {
			if ormprisma.IsGeneratedPrismaFile(ast.GetSourceFileOfNode(declaration)) {
				return symbol
			}
		}
	}
	return nil
}

func previousCreation(reference, nextStatement *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(reference)
	if symbol == nil {
		return nil
	}
	binding := symbol.ValueDeclaration
	if binding == nil || !ast.IsVariableDeclaration(binding) || !ast.IsIdentifier(binding.Name()) ||
		binding.Initializer() == nil || tsx.Parent(binding).Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	statement := variableStatement(binding)
	// A statement's full span begins at the end of its preceding sibling, including
	// intervening trivia. This avoids walking all previous statements for every write.
	if statement == nil || tsx.Parent(statement) != tsx.Parent(nextStatement) || statement.End() != nextStatement.Pos() {
		return nil
	}
	value := transactionUnwrap(binding.Initializer())
	if !ast.IsAwaitExpression(value) {
		return nil
	}
	create := transactionUnwrap(value.Expression())
	if ast.IsCallExpression(create) && isMethodCall(create) && tsx.Unreparse(create.Expression()).Name().Text() == "create" && !ast.IsOptionalChain(create) {
		return create
	}
	return nil
}

func inTransaction(statement *ast.Node, typeChecker *checker.Checker) *ast.Node {
	return tsx.FindAncestor(statement, func(ancestor *ast.Node) bool {
		return ast.IsCallExpression(ancestor) && isMethodCall(ancestor) && ormpool.IsPrismaTransactionMethod(tsx.Unreparse(ancestor.Expression()).Name(), typeChecker)
	})
}

func CheckDependentWrites(call *ast.Node, context *rule.Context) {
	method := tsx.Unreparse(call.Expression())
	if !isMethodCall(call) || (method.Name().Text() != "create" && method.Name().Text() != "createMany") || ast.IsOptionalChain(call) || len(tsx.Arguments(call)) != 1 {
		return
	}
	statement := directlyAwaitedStatement(call)
	if statement == nil || !isStatementBlock(tsx.Parent(statement)) {
		return
	}
	dataField := ormpool.ObjectField(transactionUnwrap(tsx.Arguments(call)[0]), "data")
	if dataField == nil || !ast.IsPropertyAssignment(dataField) {
		return
	}
	data := transactionUnwrap(dataField.Initializer())
	rows := []*ast.Node{data}
	if ast.IsArrayLiteralExpression(data) {
		rows = data.Elements()
	}
	typeChecker := context.Checker
	for _, row := range rows {
		for _, dependency := range dependencies(transactionUnwrap(row)) {
			parent := previousCreation(dependency.reference, statement, typeChecker)
			if parent == nil {
				continue
			}
			parentModel, _ := ormprisma.PrismaModelName(context.FS(), tsx.Unreparse(parent.Expression()).Name(), typeChecker)
			childModel, _ := ormprisma.PrismaModelName(context.FS(), method.Name(), typeChecker)
			if parentModel == "" || childModel == "" || parentModel == childModel {
				continue
			}
			client := fullClient(parent, typeChecker)
			if client == nil || client != fullClient(call, typeChecker) || inTransaction(statement, typeChecker) != nil {
				continue
			}
			if dependency.relation != nil && (method.Name().Text() != "create" || !isGeneratedRelation(method.Name(), childModel, *dependency.relation, context)) {
				continue
			}
			context.Report(method.Name(), "prisma-dependent-writes", "The "+childModel+" write uses a value from the preceding "+parentModel+" creation. If both must succeed or roll back together, wrap both in `prisma.$transaction(async tx => { ... })` using `tx`, or use a nested `create` on the parent.", "", nil)
			return
		}
	}
}
