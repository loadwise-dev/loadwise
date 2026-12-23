package relcore

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Read-only tables: they are only looked up, never iterated into output.
var mikroOrmOwners = map[string]bool{"EntityManager": true, "SqlEntityManager": true, "EntityRepository": true, "SqlEntityRepository": true}
var mikroOrmManagers = map[string]bool{"EntityManager": true, "SqlEntityManager": true, "MongoEntityManager": true}
var typeormOwnerFamilies = map[string]string{
	"Repository":         "TypeORM",
	"EntityManager":      "TypeORM EntityManager",
	"DataSource":         "TypeORM DataSource",
	"QueryRunner":        "TypeORM QueryRunner",
	"SelectQueryBuilder": "TypeORM SelectQueryBuilder",
}

// TypeORM and forks published under a scope, such as @n8n/typeorm; @nestjs/typeorm only wires
// TypeORM into Nest.
var typeormPackage = jsre.MustCompile(`^(?:@[^/]+\/)?typeorm$`, "")
var mikroOrmPackage = jsre.MustCompile(`^(?:@mikro-orm\/.+|@medusajs\/framework\/mikro-orm(?:\/.+)?)$`, "")

const maxHeritageDepth = 4

// IsTypeormPackage takes name == "" for the TS undefined.
func IsTypeormPackage(name string) bool {
	return name != "" && name != "@nestjs/typeorm" && typeormPackage.Test(name)
}

// namespaceMember returns nil, nil where the TS returns undefined.
func namespaceMember(name *ast.Node) (namespace *ast.Node, member *ast.Node) {
	if ast.IsQualifiedName(name) {
		return name.AsQualifiedName().Left, name.AsQualifiedName().Right
	}
	if ast.IsPropertyAccessExpression(name) {
		return name.Expression(), name.Name()
	}
	return nil, nil
}

func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

func importSpecifierName(name *ast.Node, checkerInstance *checker.Checker, matchesModule func(specifier string) bool) *string {
	if ast.IsIdentifier(name) {
		declaration := firstDeclaration(checkerInstance.GetSymbolAtLocation(name))
		if declaration == nil || !ast.IsImportSpecifier(declaration) {
			return nil
		}
		specifier := declaration.Parent.Parent.Parent.ModuleSpecifier()
		if ast.IsStringLiteral(specifier) && matchesModule(specifier.Text()) {
			imported := declaration.AsImportSpecifier()
			importedName := imported.Name()
			if imported.PropertyName != nil {
				importedName = imported.PropertyName
			}
			text := importedName.Text()
			return &text
		}
		return nil
	}
	// `Mikro.EntityManager` through `import * as Mikro from '@mikro-orm/core'`.
	namespace, member := namespaceMember(name)
	if namespace == nil || !ast.IsIdentifier(namespace) || !ast.IsIdentifier(member) {
		return nil
	}
	declaration := firstDeclaration(checkerInstance.GetSymbolAtLocation(namespace))
	if declaration == nil || !ast.IsNamespaceImport(declaration) {
		return nil
	}
	specifier := declaration.Parent.Parent.ModuleSpecifier()
	if ast.IsStringLiteral(specifier) && matchesModule(specifier.Text()) {
		text := member.Text()
		return &text
	}
	return nil
}

// The exported name an identifier imports from TypeORM, whether or not the package's types are
// installed.
//
// TypeormImportOf returns nil where the TS returns undefined.
func TypeormImportOf(identifier *ast.Node, checkerInstance *checker.Checker) *string {
	return importSpecifierName(identifier, checkerInstance, func(text string) bool { return IsTypeormPackage(system.PackageNameOf(text)) })
}

func extendedClass(declaration *ast.Node) *ast.Node {
	if declaration == nil {
		return nil
	}
	heritageClauses := declaration.ClassLikeData().HeritageClauses
	if heritageClauses == nil {
		return nil
	}
	for _, clause := range heritageClauses.Nodes {
		if clause.AsHeritageClause().Token != ast.KindExtendsKeyword {
			continue
		}
		types := clause.AsHeritageClause().Types
		if types == nil || len(types.Nodes) == 0 {
			return nil
		}
		return types.Nodes[0].Expression()
	}
	return nil
}

// `Repository` imported from TypeORM, or a project class such as `class UserRepository extends
// Repository<User>`. depth is the TS default parameter (0 for a first call); "" is the TS undefined.
func classPackageOwner(
	name *ast.Node,
	checkerInstance *checker.Checker,
	resolveImport func(name *ast.Node, checkerInstance *checker.Checker) string,
	depth int,
) string {
	if depth > maxHeritageDepth || name == nil {
		return ""
	}
	if imported := resolveImport(name, checkerInstance); imported != "" {
		return imported
	}
	if !ast.IsIdentifier(name) {
		return ""
	}
	symbol := checkerInstance.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = checkerInstance.GetAliasedSymbol(symbol)
	}
	var declarations []*ast.Node
	if symbol != nil {
		declarations = symbol.Declarations
	}
	// A local `type Manager = SqlEntityManager` names the same owner.
	var aliased *ast.Node
	for _, declaration := range declarations {
		if ast.IsTypeAliasDeclaration(declaration) {
			aliased = declaration.Type()
			break
		}
	}
	if aliased != nil && ast.IsTypeReferenceNode(aliased) {
		return classPackageOwner(aliased.AsTypeReferenceNode().TypeName, checkerInstance, resolveImport, depth+1)
	}
	var classDeclaration *ast.Node
	for _, declaration := range declarations {
		if ast.IsClassDeclaration(declaration) {
			classDeclaration = declaration
			break
		}
	}
	return classPackageOwner(extendedClass(classDeclaration), checkerInstance, resolveImport, depth+1)
}

func enclosingClass(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsClassLike(current) {
			return current
		}
		if ast.IsFunctionLike(current) && !ast.IsArrowFunction(current) && !ast.IsClassLike(tsx.Parent(current)) {
			return nil
		}
	}
	return nil
}

// `getActiveManager<SqlEntityManager>(ctx)` declared to return its type parameter returns the
// manager its type argument names; an unresolved, unannotated, `any` or `List<T>` return proves
// nothing.
func returnsTypeArgument(call *ast.Node, checkerInstance *checker.Checker) bool {
	signature := checkerInstance.GetResolvedSignature(call)
	if signature == nil {
		return false
	}
	declaration := signature.Declaration()
	if declaration == nil || !ast.IsFunctionLike(declaration) {
		return false
	}
	returned := tsx.DeclaredType(declaration)
	if returned == nil {
		return false
	}
	typeParameters := tsx.WithoutReparsed(declaration.TypeParameters())
	if len(typeParameters) == 0 {
		return false
	}
	return ast.IsTypeReferenceNode(returned) &&
		ast.IsIdentifier(returned.AsTypeReferenceNode().TypeName) &&
		returned.AsTypeReferenceNode().TypeName.Text() == typeParameters[0].Name().Text()
}

// ormOwnersDeclaredTypeNode returns the declared type node of a receiver (collections.DeclaredTypeNode is another
// function of a similar name).
func ormOwnersDeclaredTypeNode(receiver *ast.Node, checkerInstance *checker.Checker) *ast.Node {
	value := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	name := value
	if ast.IsPropertyAccessExpression(value) {
		name = value.Name()
	}
	if !ast.IsIdentifier(name) {
		return nil
	}
	var declaration *ast.Node
	if symbol := checkerInstance.GetSymbolAtLocation(name); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil &&
		(ast.IsParameterDeclaration(declaration) || ast.IsPropertyDeclaration(declaration) || ast.IsVariableDeclaration(declaration)) &&
		tsx.DeclaredType(declaration) != nil {
		return tsx.DeclaredType(declaration)
	}
	if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
		initializer := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
		if ast.IsCallExpression(initializer) &&
			len(initializer.TypeArguments()) == 1 &&
			returnsTypeArgument(initializer, checkerInstance) {
			return initializer.TypeArguments()[0]
		}
	}
	return nil
}

// Without TypeORM's types a method call resolves to nothing, but the receiver's declared type, such
// as an injected `Repository<User>` or `this` inside a class extending it, still names its owner.
//
// DeclaredTypeormOwner returns nil where the TS returns undefined.
func DeclaredTypeormOwner(receiver *ast.Node, checkerInstance *checker.Checker) *string {
	value := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	resolve := func(name *ast.Node, adapter *checker.Checker) string {
		imported := importSpecifierName(name, adapter, func(text string) bool { return IsTypeormPackage(system.PackageNameOf(text)) })
		if imported == nil || *imported == "" {
			return ""
		}
		return typeormOwnerFamilies[*imported]
	}
	var owner string
	if value.Kind == ast.KindThisKeyword {
		owner = classPackageOwner(extendedClass(enclosingClass(value)), checkerInstance, resolve, 0)
	} else {
		typeNode := ormOwnersDeclaredTypeNode(value, checkerInstance)
		if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
			return nil
		}
		owner = classPackageOwner(typeNode.AsTypeReferenceNode().TypeName, checkerInstance, resolve, 0)
	}
	if owner == "" {
		return nil
	}
	return &owner
}

// Without MikroORM's types (such as in a source-only monorepo), a variable typed or initialized
// with `EntityManager` / `SqlEntityManager` from `@mikro-orm/*` or `@medusajs/framework/mikro-orm/*`
// still names MikroORM as its owner.
//
// DeclaredMikroOrmReceiverName: allowed nil means the TS default set (mikroOrmOwners). Returns nil for undefined.
func DeclaredMikroOrmReceiverName(receiver *ast.Node, checkerInstance *checker.Checker, allowed map[string]bool) *string {
	if allowed == nil {
		allowed = mikroOrmOwners
	}
	value := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	resolve := func(name *ast.Node, adapter *checker.Checker) string {
		imported := importSpecifierName(name, adapter, func(text string) bool { return mikroOrmPackage.Test(text) })
		if imported != nil && allowed[*imported] {
			return *imported
		}
		return ""
	}
	var owner string
	if value.Kind == ast.KindThisKeyword {
		owner = classPackageOwner(extendedClass(enclosingClass(value)), checkerInstance, resolve, 0)
	} else {
		typeNode := ormOwnersDeclaredTypeNode(value, checkerInstance)
		if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) {
			return nil
		}
		owner = classPackageOwner(typeNode.AsTypeReferenceNode().TypeName, checkerInstance, resolve, 0)
	}
	if owner == "" {
		return nil
	}
	return &owner
}

// DeclaredMikroOrmOwner: allowed nil means the TS default set (mikroOrmOwners). Returns nil for undefined.
func DeclaredMikroOrmOwner(receiver *ast.Node, checkerInstance *checker.Checker, allowed map[string]bool) *string {
	if name := DeclaredMikroOrmReceiverName(receiver, checkerInstance, allowed); name != nil && *name != "" {
		owner := "MikroORM"
		return &owner
	}
	return nil
}

type packageOwnerRule struct {
	packagePrefix string
	families      map[string]string
}

// The declaring class name decides the family, but only inside the package that ships it.
var packageOwnerRules = []packageOwnerRule{
	{packagePrefix: "sequelize/", families: map[string]string{"Model": "Sequelize"}},
	{packagePrefix: "@sequelize/core/", families: map[string]string{
		"Model":           "Sequelize",
		"ModelTypeScript": "Sequelize",
	}},
	{packagePrefix: "mongoose/", families: map[string]string{
		"Model":    "Mongoose Model",
		"Query":    "Mongoose Query",
		"Document": "Mongoose Document",
	}},
	{packagePrefix: "knex/", families: map[string]string{
		"QueryInterface": "Knex",
		"QueryBuilder":   "Knex",
	}},
	{packagePrefix: "kysely/", families: map[string]string{
		"SelectQueryBuilder": "Kysely",
		"QueryCreator":       "Kysely",
		"InsertQueryBuilder": "Kysely",
		"UpdateQueryBuilder": "Kysely",
		"DeleteQueryBuilder": "Kysely",
	}},
	{packagePrefix: "objection/", families: map[string]string{
		"Model":        "Objection",
		"QueryBuilder": "Objection",
	}},
	{packagePrefix: "mongodb/", families: map[string]string{
		"Collection":        "MongoDB",
		"AbstractCursor":    "MongoDB",
		"FindCursor":        "MongoDB",
		"AggregationCursor": "MongoDB",
	}},
	// Promise and callback connections, pools and the base classes newer typings declare the methods on.
	{packagePrefix: "mysql2/", families: map[string]string{
		"Connection":     "mysql2",
		"Pool":           "mysql2",
		"PoolConnection": "mysql2",
		"PoolNamespace":  "mysql2",
		"QueryableBase":  "mysql2",
		"ExecutableBase": "mysql2",
	}},
	{packagePrefix: "@mikro-orm/", families: map[string]string{
		"EntityManager":       "MikroORM",
		"SqlEntityManager":    "MikroORM",
		"EntityRepository":    "MikroORM",
		"SqlEntityRepository": "MikroORM",
	}},
	{packagePrefix: "payload/", families: map[string]string{"BasePayload": "Payload"}},
}

// declaredOwner returns "" where the TS returns undefined; no family is named "".
func declaredOwner(declaration *ast.Node) string {
	owner := declaration.Parent
	if ast.IsTypeLiteralNode(owner) && ast.IsConstructSignatureDeclaration(owner.Parent) {
		// mysql2 declares query and execute on the anonymous instance of a
		// mixin constructor. The package check below still applies.
		owner = tsx.FindAncestor(owner, ast.IsFunctionDeclaration)
		if owner == nil || owner.Name() == nil || (owner.Name().Text() != "QueryableBase" && owner.Name().Text() != "ExecutableBase") {
			return ""
		}
	} else if (!ast.IsClassDeclaration(owner) && !ast.IsInterfaceDeclaration(owner)) || owner.Name() == nil {
		return ""
	}
	file := ast.GetSourceFileOfNode(declaration)
	if !file.IsDeclarationFile {
		return ""
	}
	segments := strings.Split(system.NormalizeSlashes(file.FileName()), "/node_modules/")
	if len(segments) < 2 {
		return ""
	}
	packagePath := segments[len(segments)-1]
	if IsTypeormPackage(system.PackageNameOf(packagePath)) {
		if typeormFamily, found := typeormOwnerFamilies[owner.Name().Text()]; found {
			return typeormFamily
		}
	}
	for _, candidate := range packageOwnerRules {
		if strings.HasPrefix(packagePath, candidate.packagePrefix) {
			return candidate.families[owner.Name().Text()]
		}
	}
	return ""
}

// SymbolOwner returns nil where the TS returns undefined.
func SymbolOwner(symbol *ast.Symbol) *string {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	owner := declaredOwner(symbol.Declarations[0])
	if owner == "" {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if declaredOwner(declaration) != owner {
			return nil
		}
	}
	return &owner
}

// MethodOwner returns nil where the TS returns undefined.
func MethodOwner(name *ast.Node, checkerInstance *checker.Checker) *string {
	return SymbolOwner(checkerInstance.GetSymbolAtLocation(name))
}

// TypeORM `manager.find(Item, options)` names the entity before the options.
//
// ListOptionsArgument returns nil where the TS returns undefined.
func ListOptionsArgument(call *ast.Node, member *ast.Node, checkerInstance *checker.Checker) *ast.Node {
	index := 0
	if owner := MethodOwner(member, checkerInstance); owner != nil && *owner == "TypeORM EntityManager" {
		index = 1
	}
	arguments := call.Arguments()
	if index >= len(arguments) {
		return nil
	}
	return arguments[index]
}

// Whether the receiver is declared as a MikroORM EntityManager rather than a repository, without MikroORM's types.
func DeclaredMikroOrmManager(receiver *ast.Node, checkerInstance *checker.Checker) bool {
	owner := DeclaredMikroOrmOwner(receiver, checkerInstance, mikroOrmManagers)
	return owner != nil && *owner == "MikroORM"
}
