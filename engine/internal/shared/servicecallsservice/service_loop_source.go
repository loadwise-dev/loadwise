// Port of lib/performance/query-loops/service-loop-source.ts.
package servicecallsservice

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Never mutated after initialisation.
var prismaReads = jskit.NewSet("findUnique", "findUniqueOrThrow", "findFirst", "findFirstOrThrow", "findMany", "count")
var forwardedClient = jsre.MustCompile(`^(?:\.\.?\/)+generated\/prisma\/client(?:\.[cm]?[jt]s)?$`, "")

const maximumAliasDepth = 3

var medusaTypeModules = jskit.NewSet("@medusajs/framework/types", "@medusajs/types")

func immutableReceiver(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for depth := 0; depth < maximumAliasDepth && ast.IsIdentifier(value); depth++ {
		constant := collections.UnchangedConstant(value, typeChecker)
		if constant == nil {
			break
		}
		value = ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
	}
	return value
}

// valueDeclarationAt is `checker.getSymbolAtLocation(node)?.valueDeclaration`.
func valueDeclarationAt(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if symbol := typeChecker.GetSymbolAtLocation(node); symbol != nil {
		return symbol.ValueDeclaration
	}
	return nil
}

// A source-only Medusa application may be missing its framework declarations, but the annotated
// receiver still names the SDK's internal service interface through its import.
func HasMedusaListAnnotation(access *ast.Node, checker *checker.Checker) bool {
	receiver := immutableReceiver(tsx.Unreparse(access.Expression()), checker)
	name := receiver
	if ast.IsPropertyAccessExpression(receiver) {
		name = receiver.Name()
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	declaredType := collections.DeclaredTypeNode(valueDeclarationAt(name, checker))
	if declaredType == nil || !ast.IsTypeReferenceNode(declaredType) {
		return false
	}
	typeName := declaredType.AsTypeReferenceNode().TypeName
	if ast.IsIdentifier(typeName) {
		binding := coresyntaxast.ResolveImportedBinding(typeName, checker, nil)
		return binding != nil && binding.Exported != nil && *binding.Exported == "IMedusaInternalService" &&
			medusaTypeModules.Has(binding.Module)
	}
	qualified := typeName.AsQualifiedName()
	if qualified.Right.Text() != "IMedusaInternalService" {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(qualified.Left, checker, nil)
	return binding != nil && binding.Exported != nil && *binding.Exported == "ModulesSdkTypes" &&
		medusaTypeModules.Has(binding.Module)
}

func medusaUtility(expression *ast.Node, name string, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(expression) {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(expression, typeChecker, nil)
	return binding != nil && binding.Module == "@medusajs/framework/utils" && binding.Exported != nil &&
		*binding.Exported == name
}

func registeredEntity(owner *ast.Node, field *ast.Node, typeChecker *checker.Checker) bool {
	fieldType := tsx.DeclaredType(field)
	var entity *ast.Node
	if fieldType != nil && ast.IsTypeReferenceNode(fieldType) {
		if typeArguments := fieldType.TypeArguments(); len(typeArguments) > 0 {
			entity = typeArguments[0]
		}
	}
	if entity == nil || !ast.IsTypeReferenceNode(entity) || !ast.IsIdentifier(entity.AsTypeReferenceNode().TypeName) {
		return false
	}
	infer := coresyntaxast.ResolveImportedBinding(entity.AsTypeReferenceNode().TypeName, typeChecker, nil)
	var query *ast.Node
	if typeArguments := entity.TypeArguments(); len(typeArguments) > 0 {
		query = typeArguments[0]
	}
	if infer == nil || infer.Exported == nil || *infer.Exported != "InferEntityType" ||
		!medusaTypeModules.Has(infer.Module) ||
		query == nil ||
		!ast.IsTypeQueryNode(query) ||
		!ast.IsIdentifier(query.AsTypeQueryNode().ExprName) {
		return false
	}
	model := query.AsTypeQueryNode().ExprName.Text()
	var base *ast.Node
	if heritageClauses := owner.ClassLikeData().HeritageClauses; heritageClauses != nil {
		for _, clause := range heritageClauses.Nodes {
			if clause.AsHeritageClause().Token != ast.KindExtendsKeyword {
				continue
			}
			if types := clause.AsHeritageClause().Types.Nodes; len(types) > 0 {
				base = types[0].Expression()
			}
			break
		}
	}
	if base == nil || !ast.IsCallExpression(base) || len(tsx.Arguments(base)) == 0 {
		return false
	}
	factory := tsx.Unreparse(base.Expression())
	if !ast.IsPropertyAccessExpression(factory) ||
		factory.Name().Text() != "MedusaService" ||
		!medusaUtility(tsx.Unreparse(factory.Expression()), "ModulesSdkUtils", typeChecker) {
		return false
	}
	argument := ast.SkipOuterExpressions(tsx.Arguments(base)[0], ast.OEKAll)
	models := argument
	if ast.IsIdentifier(argument) {
		models = requestsql.SingleUseConstSource(argument, typeChecker)
	}
	if models == nil || !ast.IsObjectLiteralExpression(models) {
		return false
	}
	properties := models.Properties()
	for _, property := range properties {
		if !ast.IsShorthandPropertyAssignment(property) {
			return false
		}
	}
	for _, property := range properties {
		if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() == model {
			return true
		}
	}
	return false
}

// serviceMembers lists the property and element accesses of the class that name `name`, in source order.
func serviceMembers(owner *ast.Node, name string) []*ast.Node {
	var members []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
			if memberName, ok := coresyntaxast.StaticMemberName(node); ok && memberName == name {
				members = append(members, node)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(owner)
	return members
}

// A service that escapes to an alias can have its list implementation replaced there.
func stableServiceUse(member *ast.Node) bool {
	receiver := sharedmisc.OutermostExpression(member)
	use := tsx.Parent(receiver)
	if (!ast.IsPropertyAccessExpression(use) && !ast.IsElementAccessExpression(use)) ||
		tsx.Unreparse(use.Expression()) != receiver {
		return tsx.Unreparse(member.Expression()).Kind != ast.KindThisKeyword
	}
	name, hasName := coresyntaxast.StaticMemberName(use)
	if hasName && name != "" && name != "list" {
		return true
	}
	property := sharedmisc.OutermostExpression(use)
	return !ast.IsAssignmentTarget(property) && !ast.IsDeleteExpression(tsx.Parent(property))
}

func injectedField(owner *ast.Node, field *ast.Node, typeChecker *checker.Checker) bool {
	if field.Initializer() != nil || !ast.IsIdentifier(field.Name()) {
		return false
	}
	injected := false
	for _, member := range serviceMembers(owner, field.Name().Text()) {
		if !ast.IsAssignmentTarget(member) {
			if !stableServiceUse(member) {
				return false
			}
			continue
		}
		write := tsx.Parent(member)
		if injected ||
			tsx.Unreparse(member.Expression()).Kind != ast.KindThisKeyword ||
			!ast.IsBinaryExpression(write) ||
			write.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
			!ast.IsIdentifier(tsx.Unreparse(write.AsBinaryExpression().Right)) {
			return false
		}
		binding := typeChecker.GetSymbolAtLocation(tsx.Unreparse(write.AsBinaryExpression().Right))
		var source *ast.Node
		if binding != nil {
			source = binding.ValueDeclaration
		}
		if source == nil || !ast.IsBindingElement(source) || source.Initializer() != nil ||
			!ast.IsObjectBindingPattern(tsx.Parent(source)) {
			return false
		}
		// A renamed binding can make an unrelated dependency look like the registered service.
		bindingElement := source.AsBindingElement()
		if bindingElement.DotDotDotToken != nil {
			return false
		}
		if bindingElement.PropertyName != nil {
			propertyName, ok := coresyntaxast.StaticPropertyName(bindingElement.PropertyName, nil)
			if !ok || propertyName != field.Name().Text() {
				return false
			}
		}
		parameter := tsx.Parent(tsx.Parent(source))
		if !ast.IsParameterDeclaration(parameter) ||
			!ast.IsConstructorDeclaration(tsx.Parent(parameter)) ||
			tsx.Parent(tsx.Parent(parameter)) != owner ||
			tsx.Parent(tsx.Parent(write)) != tsx.Parent(parameter).Body() {
			return false
		}
		writes := collections.WrittenBindings(tsx.Parent(parameter), typeChecker)
		if writes.Reassigned.Has(binding) || writes.Mutated.Has(binding) {
			return false
		}
		injected = true
	}
	return injected
}

// An interface alone can describe an in-memory service. Require a matching model registration,
// constructor wiring and a framework transaction on the method that performs the lookup.
func TransactionalMedusaList(access *ast.Node, checker *checker.Checker) bool {
	receiver := tsx.Unreparse(access.Expression())
	if !ast.IsPropertyAccessExpression(receiver) || tsx.Unreparse(receiver.Expression()).Kind != ast.KindThisKeyword {
		return false
	}
	field := valueDeclarationAt(receiver.Name(), checker)
	if field == nil || !ast.IsPropertyDeclaration(field) || !ast.IsClassDeclaration(tsx.Parent(field)) {
		return false
	}
	method := tsx.FindAncestor(access, ast.IsMethodDeclaration)
	if method == nil || tsx.Parent(method) != tsx.Parent(field) {
		return false
	}
	transactional := false
	for _, decorator := range method.Decorators() {
		expression := decorator.Expression()
		if ast.IsCallExpression(expression) && medusaUtility(tsx.Unreparse(expression.Expression()), "InjectTransactionManager", checker) {
			transactional = true
			break
		}
	}
	return transactional && registeredEntity(tsx.Parent(field), field, checker) && injectedField(tsx.Parent(field), field, checker)
}

func importedClientFile(name *ast.Node, typeChecker *checker.Checker) *ast.SourceFile {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) != 1 || !ast.IsImportSpecifier(symbol.Declarations[0]) {
		return nil
	}
	declaration := tsx.Parent(tsx.Parent(tsx.Parent(symbol.Declarations[0])))
	target := typeChecker.GetSymbolAtLocation(declaration.ModuleSpecifier())
	if target != nil && len(target.Declarations) == 1 && ast.IsSourceFile(target.Declarations[0]) {
		return target.Declarations[0].AsSourceFile()
	}
	return nil
}

func isGeneratedClientForwarder(file *ast.SourceFile, typeChecker *checker.Checker) bool {
	if ormprisma.IsGeneratedPrismaFile(file) {
		return true
	}
	statements := tsx.Statements(file.AsNode())
	if len(statements) != 1 {
		return false
	}
	statement := statements[0]
	if !ast.IsExportDeclaration(statement) {
		return false
	}
	exportDeclaration := statement.AsExportDeclaration()
	if exportDeclaration.IsTypeOnly ||
		exportDeclaration.ExportClause != nil ||
		exportDeclaration.ModuleSpecifier == nil ||
		!ast.IsStringLiteral(exportDeclaration.ModuleSpecifier) ||
		!forwardedClient.Test(exportDeclaration.ModuleSpecifier.Text()) {
		return false
	}
	target := typeChecker.GetSymbolAtLocation(exportDeclaration.ModuleSpecifier)
	if target != nil && len(target.Declarations) == 1 && ast.IsSourceFile(target.Declarations[0]) {
		return ormprisma.IsGeneratedPrismaFile(target.Declarations[0].AsSourceFile())
	}
	return true
}

func declaredPrismaClient(expression *ast.Node, typeChecker *checker.Checker) *ast.SourceFile {
	receiver := immutableReceiver(expression, typeChecker)
	name := receiver
	if ast.IsPropertyAccessExpression(receiver) {
		name = receiver.Name()
	}
	if !ast.IsIdentifier(name) {
		return nil
	}
	declaredType := collections.DeclaredTypeNode(valueDeclarationAt(name, typeChecker))
	if declaredType == nil || !ast.IsTypeReferenceNode(declaredType) || !ast.IsIdentifier(declaredType.AsTypeReferenceNode().TypeName) {
		return nil
	}
	typeName := declaredType.AsTypeReferenceNode().TypeName
	imported := coresyntaxast.ResolveImportedBinding(typeName, typeChecker, nil)
	if imported == nil || imported.Exported == nil || *imported.Exported != "PrismaClient" {
		return nil
	}
	clientFile := importedClientFile(typeName, typeChecker)
	if clientFile == nil {
		return nil
	}
	if imported.Module == "@prisma/client" || isGeneratedClientForwarder(clientFile, typeChecker) {
		return clientFile
	}
	return nil
}

// In a source-only checkout a project wrapper can be resolved even when its generated Prisma
// types are absent. Identify the imported client and the declared schema delegate before
// counting an executed read from the helper.
func ProvenSourcePrismaRead(fileSystem vfs.FS, call *ast.Node, access *ast.Node, checker *checker.Checker) bool {
	if !prismaReads.Has(access.Name().Text()) || !ormprisma.ConsumesPrismaQuery(call, checker) {
		return false
	}
	delegate := immutableReceiver(tsx.Unreparse(access.Expression()), checker)
	if !ast.IsPropertyAccessExpression(delegate) {
		return false
	}
	clientFile := declaredPrismaClient(tsx.Unreparse(delegate.Expression()), checker)
	return clientFile != nil &&
		checker.GetSymbolAtLocation(delegate.Name()) == nil &&
		ormprisma.PackageSchemaDelegates(fileSystem, clientFile.FileName()).Has(delegate.Name().Text())
}

func isAwaitedFindOne(access *ast.Node) bool {
	call := tsx.Parent(access)
	return access.Name().Text() == "findOne" &&
		ast.IsCallExpression(call) &&
		tsx.Unreparse(call.Expression()) == access &&
		ast.IsAwaitExpression(tsx.Parent(call))
}

// Const prevents rebinding, but even other method calls on the scope can change its behavior.
func unmodifiedScope(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	receiver := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsIdentifier(receiver) {
		return receiver
	}
	constant := collections.UnchangedConstant(receiver, typeChecker)
	if constant == nil || !ast.IsMethodDeclaration(constant.Scope) || constant.Scope.Body() == nil {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(receiver)
	if symbol == nil {
		return nil
	}
	references, _ := sharedmisc.IdentifiersByName(constant.Scope.Body()).Get(receiver.Text())
	for _, reference := range references {
		if reference == constant.Binding.Name() || typeChecker.GetSymbolAtLocation(reference) != symbol {
			continue
		}
		member := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()) != reference || !isAwaitedFindOne(member) {
			return nil
		}
	}
	return ast.SkipOuterExpressions(constant.Binding.Initializer(), ast.OEKAll)
}

// This proves the method body when it runs on its declaring class. The caller must separately prove
// it is invoked on that class, since inherited calls can dispatch scope and findOne on a subclass.
func ProvenSourceSequelizeScopeRead(call *ast.Node, access *ast.Node, checker *checker.Checker) bool {
	if !isAwaitedFindOne(access) {
		return false
	}
	scope := unmodifiedScope(tsx.Unreparse(access.Expression()), checker)
	if scope == nil || !ast.IsCallExpression(scope) || !ast.IsPropertyAccessExpression(tsx.Unreparse(scope.Expression())) {
		return false
	}
	scopeAccess := tsx.Unreparse(scope.Expression())
	receiver, name := scopeAccess.Expression(), scopeAccess.Name()
	if tsx.Unreparse(receiver).Kind != ast.KindThisKeyword || name.Text() != "scope" {
		return false
	}
	method := tsx.FindAncestor(scope, ast.IsFunctionLike)
	return method != nil &&
		ast.IsMethodDeclaration(method) &&
		tsx.FindAncestor(call, ast.IsFunctionLike) == method &&
		ast.GetCombinedModifierFlags(method)&ast.ModifierFlagsStatic != 0 &&
		ast.IsClassDeclaration(tsx.Parent(method)) &&
		perfanalysis.HasInheritedSequelizeScopedRead(tsx.Parent(method), checker)
}
