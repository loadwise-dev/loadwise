package perfanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type importReference struct {
	module string
	// name is nil when the TS value is undefined.
	name *string
}

type nestInjection struct {
	module string
	family model.ModelFamily
}

// Without an installed package every ORM call resolves to nothing. These readers recognise a receiver from the
// project's own model declarations and the package its imports name, so they only ever rate a call as "probably this
// ORM" (reduced precision, like the schema.prisma fallback in prisma.cjs).
func familyModule(family model.ModelFamily, module string) bool {
	switch family {
	case model.ModelFamilyTypeorm:
		return module != "@nestjs/typeorm" && isTypeormModule(module)
	case model.ModelFamilyMongoose:
		return module == "mongoose"
	case model.ModelFamilySequelize:
		return module == "sequelize" || module == "sequelize-typescript" || module == "@sequelize/core"
	case model.ModelFamilyDrizzle:
		return module == "drizzle-orm" || strings.HasPrefix(module, "drizzle-orm/")
	case model.ModelFamilyKnex:
		return module == "knex"
	case model.ModelFamilyKysely:
		return module == "kysely"
	}
	return false
}

// isTypeormModule is /^(?:@[^/]+\/)?typeorm$/.test(module) (Go's regexp is avoided only for the shared spelling of `$`,
// which JavaScript does not match before a trailing newline).
func isTypeormModule(module string) bool {
	if module == "typeorm" {
		return true
	}
	if !strings.HasPrefix(module, "@") {
		return false
	}
	scopeEnd := strings.Index(module, "/")
	return scopeEnd > 1 && module[scopeEnd+1:] == "typeorm"
}

var familyPackages = map[model.ModelFamily][]string{
	model.ModelFamilyTypeorm:   {"typeorm", "@n8n/typeorm"},
	model.ModelFamilyMongoose:  {"mongoose"},
	model.ModelFamilySequelize: {"sequelize", "sequelize-typescript", "@sequelize/core"},
	model.ModelFamilyDrizzle:   {"drizzle-orm"},
	model.ModelFamilyKnex:      {"knex"},
	model.ModelFamilyKysely:    {"kysely"},
}

var nestInjectionByDecorator = map[string]nestInjection{
	"InjectRepository": {module: "@nestjs/typeorm", family: model.ModelFamilyTypeorm},
	"InjectModel":      {module: "@nestjs/mongoose", family: model.ModelFamilyMongoose},
}

var drizzleTableFunctions = map[string]bool{"pgTable": true, "mysqlTable": true, "sqliteTable": true, "singlestoreTable": true}
var drizzleTableArgumentMethods = map[string]bool{"from": true, "insert": true, "update": true, "delete": true}
var sequelizeBaseNames = map[string]bool{"Model": true}
var typeormBaseNames = map[string]bool{"BaseEntity": true}

const maxHeritageDepth = 4

// maxAliasHops bounds how many import aliases are followed.

// requiredModule is the `x` in `require('x')`, or nil for any other expression.
func requiredModule(expression *ast.Node) *ast.Node {
	if expression == nil || !ast.IsCallExpression(expression) || len(expression.Arguments()) != 1 {
		return nil
	}
	callee := tsx.Unreparse(expression.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "require" {
		return nil
	}
	return expression.Arguments()[0]
}

func moduleOfDeclaration(declaration *ast.Node) *ast.Node {
	switch {
	case ast.IsImportSpecifier(declaration):
		return declaration.Parent.Parent.Parent.ModuleSpecifier()
	case ast.IsNamespaceImport(declaration):
		return declaration.Parent.Parent.ModuleSpecifier()
	case ast.IsImportClause(declaration):
		return declaration.Parent.ModuleSpecifier()
	case ast.IsVariableDeclaration(declaration):
		return requiredModule(tsx.Unreparse(declaration.Initializer()))
	case ast.IsBindingElement(declaration) && ast.IsObjectBindingPattern(declaration.Parent):
		return requiredModule(tsx.Unreparse(declaration.Parent.Parent.Initializer()))
	}
	return nil
}

// importedName is the name an import or a destructured `require` takes from its module; `default` for the whole
// module. The second result is false for undefined.
func importedName(declaration *ast.Node) (string, bool) {
	if ast.IsImportSpecifier(declaration) || ast.IsBindingElement(declaration) {
		return textOfName(declaration.PropertyNameOrName())
	}
	return "default", true
}

func textOfName(name *ast.Node) (string, bool) {
	if ast.IsIdentifier(name) || ast.IsStringLiteral(name) || ast.IsNumericLiteral(name) {
		return name.Text(), true
	}
	return "", false
}

func importOf(identifier *ast.Node, typeChecker *checker.Checker) *importReference {
	if identifier == nil || !ast.IsIdentifier(identifier) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	specifier := moduleOfDeclaration(declaration)
	if specifier == nil || !ast.IsStringLiteral(specifier) {
		return nil
	}
	reference := &importReference{module: specifier.Text()}
	if name, ok := importedName(declaration); ok {
		reference.name = &name
	}
	return reference
}

// importedFrom: `names` is nil for the omitted argument.
func importedFrom(identifier *ast.Node, family model.ModelFamily, typeChecker *checker.Checker, names map[string]bool) bool {
	imported := importOf(identifier, typeChecker)
	return imported != nil && familyModule(family, imported.module) &&
		(names == nil || (imported.name != nil && names[*imported.name]))
}

// namespaceMember is `mongoose.model`: the member name when the object is an import of the family (namespace or
// default).
func namespaceMember(callee *ast.Node, family model.ModelFamily, typeChecker *checker.Checker) (string, bool) {
	if ast.IsPropertyAccessExpression(callee) && importedFrom(callee.Expression(), family, typeChecker, nil) {
		return callee.Name().Text(), true
	}
	return "", false
}

func calleeIsFromFamily(callee *ast.Node, family model.ModelFamily, name string, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(callee) {
		return importedFrom(callee, family, typeChecker, map[string]bool{name: true})
	}
	member, ok := namespaceMember(callee, family, typeChecker)
	return ok && member == name
}

func projectDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	return symbolDeclaration(ResolvedSymbol(node, typeChecker))
}

func hasDecorator(declaration *ast.Node, family model.ModelFamily, name string, typeChecker *checker.Checker) bool {
	for _, decorator := range DecoratorsOf(declaration) {
		call := DecoratorCall(decorator)
		if call != nil && importedFrom(call.Callee, family, typeChecker, map[string]bool{name: true}) {
			return true
		}
	}
	return false
}

func extendedExpression(declaration *ast.Node) *ast.Node {
	clauses := declaration.ClassLikeData().HeritageClauses
	if clauses == nil {
		return nil
	}
	for _, clause := range clauses.Nodes {
		if clause.AsHeritageClause().Token != ast.KindExtendsKeyword {
			continue
		}
		types := clause.AsHeritageClause().Types.Nodes
		if len(types) == 0 {
			return nil
		}
		return types[0].Expression()
	}
	return nil
}

// StableModelBinding is `stableModelBinding(identifier, checker)`.
func StableModelBinding(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	return symbol != nil && !collections.MayChange(symbol, ast.GetSourceFileOfNode(identifier).AsNode(), typeChecker)
}

func isRuntimeNamedImport(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	return ast.IsImportSpecifier(declaration) && !declaration.IsTypeOnly() && !declaration.Parent.Parent.IsTypeOnly()
}

// extendsFamilyBase: `excludedStaticMembers` is nil for the omitted argument.
func extendsFamilyBase(
	declaration *ast.Node,
	family model.ModelFamily,
	typeChecker *checker.Checker,
	depth int,
	excludedStaticMembers map[string]bool,
) bool {
	if excludedStaticMembers != nil {
		for _, member := range declaration.Members() {
			if ast.IsClassStaticBlockDeclaration(member) {
				return false
			}
			if ast.GetCombinedModifierFlags(member)&ast.ModifierFlagsStatic == 0 {
				continue
			}
			name, ok := coresyntaxast.StaticPropertyName(member.Name(), nil)
			if !ok || excludedStaticMembers[name] {
				return false
			}
		}
	}
	var base *ast.Node
	if depth <= maxHeritageDepth {
		base = extendedExpression(declaration)
	}
	if base == nil || !ast.IsIdentifier(base) {
		return false
	}
	if excludedStaticMembers != nil &&
		(declaration.Name() == nil || !StableModelBinding(declaration.Name(), typeChecker) || !StableModelBinding(base, typeChecker)) {
		return false
	}
	baseNames := typeormBaseNames
	if family == model.ModelFamilySequelize {
		baseNames = sequelizeBaseNames
	}
	// The scoped-read proof depends on the package binding itself, unlike model-family classification.
	if importedFrom(base, family, typeChecker, baseNames) {
		return excludedStaticMembers == nil || isRuntimeNamedImport(base, typeChecker)
	}
	baseDeclaration := projectDeclaration(base, typeChecker)
	return baseDeclaration != nil && ast.IsClassDeclaration(baseDeclaration) &&
		extendsFamilyBase(baseDeclaration, family, typeChecker, depth+1, excludedStaticMembers)
}

var sequelizeScopedReadMembers = map[string]bool{"scope": true, "findOne": true}

// HasInheritedSequelizeScopedRead is `hasInheritedSequelizeScopedRead(declaration, checker)`.
func HasInheritedSequelizeScopedRead(declaration *ast.Node, typeChecker *checker.Checker) bool {
	return extendsFamilyBase(declaration, model.ModelFamilySequelize, typeChecker, 0, sequelizeScopedReadMembers)
}

// HasInheritedSequelizePrimaryRead excludes local overrides of findByPk and
// the findOne and findAll methods it delegates to.
func HasInheritedSequelizePrimaryRead(receiver *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(receiver) || !StableModelBinding(receiver, typeChecker) {
		return false
	}
	// A write to Alias.findByPk is recorded against Alias, not the model.
	// StableModelBinding has already indexed this file's aliases.
	writes := collections.WrittenBindings(ast.GetSourceFileOfNode(receiver).AsNode(), typeChecker)
	if writes.Aliases.Has(receiver.Text()) {
		return false
	}
	declaration := projectDeclaration(receiver, typeChecker)
	return declaration != nil && ast.IsClassDeclaration(declaration) &&
		extendsFamilyBase(declaration, model.ModelFamilySequelize, typeChecker, 0,
			map[string]bool{"findByPk": true, "findOne": true, "findAll": true})
}

func isTypeormEntity(declaration *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsClassDeclaration(declaration) && hasDecorator(declaration, model.ModelFamilyTypeorm, "Entity", typeChecker)
}

func entityNamed(identifier *ast.Node, typeChecker *checker.Checker) bool {
	if identifier == nil || !ast.IsIdentifier(identifier) {
		return false
	}
	declaration := projectDeclaration(identifier, typeChecker)
	return declaration != nil && isTypeormEntity(declaration, typeChecker)
}

// isSequelizeModelClass is a class that is a Sequelize model by `extends Model` or by sequelize-typescript's `@Table`.
func isSequelizeModelClass(declaration *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsClassDeclaration(declaration) &&
		(hasDecorator(declaration, model.ModelFamilySequelize, "Table", typeChecker) ||
			extendsFamilyBase(declaration, model.ModelFamilySequelize, typeChecker, 0, nil))
}

func isActiveRecordEntity(declaration *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsClassDeclaration(declaration) && isTypeormEntity(declaration, typeChecker) &&
		extendsFamilyBase(declaration, model.ModelFamilyTypeorm, typeChecker, 0, nil)
}

// typeReferenceFamily returns "" for undefined.
func typeReferenceFamily(typeNode *ast.Node, typeChecker *checker.Checker) model.ModelFamily {
	if typeNode == nil || !ast.IsTypeReferenceNode(typeNode) || !ast.IsIdentifier(typeNode.AsTypeReferenceNode().TypeName) {
		return ""
	}
	typeName := typeNode.AsTypeReferenceNode().TypeName
	var argument *ast.Node
	if typeArguments := typeNode.TypeArguments(); len(typeArguments) > 0 {
		argument = typeArguments[0]
	}
	var argumentName *ast.Node
	if argument != nil && ast.IsTypeReferenceNode(argument) {
		argumentName = argument.AsTypeReferenceNode().TypeName
	}
	if importedFrom(typeName, model.ModelFamilyTypeorm, typeChecker, map[string]bool{"Repository": true}) {
		if entityNamed(argumentName, typeChecker) {
			return model.ModelFamilyTypeorm
		}
		return ""
	}
	if argument != nil && importedFrom(typeName, model.ModelFamilyMongoose, typeChecker, map[string]bool{"Model": true}) {
		return model.ModelFamilyMongoose
	}
	return ""
}

func injectionFamily(declaration *ast.Node, typeChecker *checker.Checker) model.ModelFamily {
	if declaration.Kind != ast.KindParameter && !ast.IsPropertyDeclaration(declaration) {
		return ""
	}
	for _, decoratorNode := range DecoratorsOf(declaration) {
		decorator := DecoratorCall(decoratorNode)
		if decorator == nil {
			continue
		}
		// Only a decorator named in NEST_INJECTION can be an injection; any other decorator has no `injection` to
		// compare.
		injection, known := nestInjectionByDecorator[decorator.Name]
		if !known {
			continue
		}
		imported := importOf(decorator.Callee, typeChecker)
		if imported != nil && imported.module == injection.module && imported.name != nil && *imported.name == decorator.Name {
			return injection.family
		}
	}
	return ""
}

func sequelizeInstance(identifier *ast.Node, typeChecker *checker.Checker, depth int) bool {
	declaration := projectDeclaration(identifier, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	value := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if ast.IsNewExpression(value) {
		return importedFrom(value.Expression(), model.ModelFamilySequelize, typeChecker, map[string]bool{"Sequelize": true})
	}
	return depth < maxAliasHops && ast.IsIdentifier(value) && sequelizeInstance(value, typeChecker, depth+1)
}

func initializerFamily(initializer *ast.Node, typeChecker *checker.Checker) model.ModelFamily {
	value := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	if ast.IsBinaryExpression(value) {
		if family := initializerFamily(value.AsBinaryExpression().Right, typeChecker); family != "" {
			return family
		}
		return initializerFamily(value.AsBinaryExpression().Left, typeChecker)
	}
	if !ast.IsCallExpression(value) {
		return ""
	}
	callee := value.Expression()
	if calleeIsFromFamily(callee, model.ModelFamilyMongoose, "model", typeChecker) {
		return model.ModelFamilyMongoose
	}
	calleeName := ""
	if ast.IsPropertyAccessExpression(callee) {
		calleeName = callee.Name().Text()
	} else if ast.IsIdentifier(callee) {
		calleeName = callee.Text()
	}
	if calleeName == "getRepository" {
		isTypeormCall := ast.IsPropertyAccessExpression(callee) || importedFrom(callee, model.ModelFamilyTypeorm, typeChecker, nil)
		var firstArgument *ast.Node
		if arguments := value.Arguments(); len(arguments) > 0 {
			firstArgument = arguments[0]
		}
		if isTypeormCall && entityNamed(firstArgument, typeChecker) {
			return model.ModelFamilyTypeorm
		}
		return ""
	}
	if calleeName == "define" && ast.IsPropertyAccessExpression(callee) && ast.IsIdentifier(callee.Expression()) {
		if sequelizeInstance(callee.Expression(), typeChecker, 0) {
			return model.ModelFamilySequelize
		}
		return ""
	}
	return ""
}

func declarationFamily(declaration *ast.Node, typeChecker *checker.Checker) model.ModelFamily {
	if ast.IsClassDeclaration(declaration) {
		if isSequelizeModelClass(declaration, typeChecker) {
			return model.ModelFamilySequelize
		}
		if isActiveRecordEntity(declaration, typeChecker) {
			return model.ModelFamilyTypeorm
		}
		return ""
	}
	fromType := typeReferenceFamily(DeclaredTypeOf(declaration), typeChecker)
	if fromType == "" {
		fromType = injectionFamily(declaration, typeChecker)
	}
	if fromType != "" {
		return fromType
	}
	if ast.IsVariableDeclaration(declaration) || ast.IsPropertyDeclaration(declaration) {
		if declaration.Initializer() == nil {
			return ""
		}
		return initializerFamily(declaration.Initializer(), typeChecker)
	}
	return ""
}

// modelReceiverFamily is the ORM whose project model the receiver names, such as `userRepository`, `UserModel` or
// `this.users`.
func modelReceiverFamily(receiver *ast.Node, typeChecker *checker.Checker) model.ModelFamily {
	value := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	name := value
	if ast.IsPropertyAccessExpression(value) {
		name = value.Name()
	}
	if !ast.IsIdentifier(name) {
		return ""
	}
	declaration := projectDeclaration(name, typeChecker)
	if declaration == nil {
		return ""
	}
	return declarationFamily(declaration, typeChecker)
}

// isDrizzleTable is `const users = pgTable('users', { ... })` in the project.
func isDrizzleTable(identifier *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(identifier) {
		return false
	}
	declaration := projectDeclaration(identifier, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	value := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if !ast.IsCallExpression(value) {
		return false
	}
	callee := value.Expression()
	var tableFunction string
	if ast.IsIdentifier(callee) {
		tableFunction = callee.Text()
	} else if ast.IsPropertyAccessExpression(callee) {
		tableFunction = callee.Name().Text()
	} else {
		return false
	}
	if !drizzleTableFunctions[tableFunction] {
		return false
	}
	root := callee
	if ast.IsPropertyAccessExpression(callee) {
		root = callee.Expression()
	}
	return importedFrom(root, model.ModelFamilyDrizzle, typeChecker, nil)
}

func drizzleClient(identifier *ast.Node, typeChecker *checker.Checker, depth int) bool {
	declaration := projectDeclaration(identifier, typeChecker)
	if declaration == nil {
		return false
	}
	declaredType := DeclaredTypeOf(declaration)
	if declaredType != nil && ast.IsTypeReferenceNode(declaredType) {
		typeName := declaredType.AsTypeReferenceNode().TypeName
		if ast.IsIdentifier(typeName) && importedFrom(typeName, model.ModelFamilyDrizzle, typeChecker, nil) {
			return true
		}
	}
	if declaration.Kind == ast.KindParameter {
		return isDrizzleTransactionParameter(declaration, typeChecker, depth)
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	value := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) {
		return importedFrom(value.Expression(), model.ModelFamilyDrizzle, typeChecker, map[string]bool{"drizzle": true})
	}
	return depth < maxAliasHops && ast.IsIdentifier(value) && drizzleClient(value, typeChecker, depth+1)
}

// isDrizzleTransactionParameter: `db.transaction(async (tx) => ...)`: the callback parameter is untyped when
// drizzle's types are missing.
func isDrizzleTransactionParameter(parameter *ast.Node, typeChecker *checker.Checker, depth int) bool {
	callback := tsx.Parent(parameter)
	if callback == nil || tsx.Parent(callback) == nil {
		return false
	}
	call := tsx.Parent(callback)
	if !ast.IsFunctionLike(callback) || !ast.IsCallExpression(call) {
		return false
	}
	isArgument := false
	for _, argument := range call.Arguments() {
		if tsx.Unreparse(argument) == callback {
			isArgument = true
			break
		}
	}
	if !isArgument {
		return false
	}
	access := call.Expression()
	return depth < maxAliasHops && ast.IsPropertyAccessExpression(access) && access.Name().Text() == "transaction" &&
		drizzleRoot(access.Expression(), typeChecker, depth+1)
}

// drizzleRoot is the identifier a chain such as `db.select().from(users)` or `db.query.users` starts from.
func drizzleRoot(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	current := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for ast.IsPropertyAccessExpression(current) || ast.IsCallExpression(current) {
		current = ast.SkipOuterExpressions(current.Expression(), ast.OEKAll)
	}
	return ast.IsIdentifier(current) && drizzleClient(current, typeChecker, depth)
}

// drizzleFamily: `call` is nil for undefined.
func drizzleFamily(access *ast.Node, call *ast.Node, typeChecker *checker.Checker) model.ModelFamily {
	var tableArgument *ast.Node
	if call != nil {
		if arguments := call.Arguments(); len(arguments) > 0 {
			tableArgument = arguments[0]
		}
	}
	namesTable := drizzleTableArgumentMethods[access.Name().Text()] && tableArgument != nil && isDrizzleTable(tableArgument, typeChecker)
	if namesTable || drizzleRoot(access.Expression(), typeChecker, 0) {
		return model.ModelFamilyDrizzle
	}
	return ""
}

// ModelFallback names the ORM a property access is recognised as when the package types are missing; nil otherwise. A
// name the checker does resolve is never second-guessed.
func ModelFallback(fileSystem vfs.FS, access *ast.Node, typeChecker *checker.Checker) *model.ModelFallback {
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	if symbol := typeChecker.GetSymbolAtLocation(access.Name()); symbol != nil && len(symbol.Declarations) > 0 {
		return nil
	}
	var call *ast.Node
	if parent := tsx.Parent(access); ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == access {
		call = parent
	}
	orm := modelReceiverFamily(access.Expression(), typeChecker)
	if orm == "" {
		orm = drizzleFamily(access, call, typeChecker)
	}
	if orm == "" {
		orm = queryBuilderChainFamily(fileSystem, access, typeChecker)
	}
	if orm == "" {
		return nil
	}
	return &model.ModelFallback{Orm: orm, Packages: familyPackages[orm]}
}

func modelFallbackInPackages(fileSystem vfs.FS, access *ast.Node, typeChecker *checker.Checker, packages []string) bool {
	fallback := ModelFallback(fileSystem, access, typeChecker)
	if fallback == nil {
		return false
	}
	for _, name := range packages {
		if containsString(fallback.Packages, name) {
			return true
		}
	}
	return false
}
