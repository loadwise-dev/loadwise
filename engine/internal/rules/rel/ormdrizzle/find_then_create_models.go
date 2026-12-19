// Port of lib/performance/orm/find-then-create-models.ts.

package ormdrizzle

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/ormresolverslibrary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schemadrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// modelTargetSite is the TS `ModelTarget`: the model a call goes through and the arguments that follow the model, when
// it names one.
type modelTargetSite struct {
	library findCreateLibrary
	model   string
	// table is nil where TypeScript has undefined.
	table *model.SchemaTable
	args  []*ast.Node
}

// Query modifiers a Mongoose lookup may chain before it is awaited.
var mongooseChain = map[string]bool{"lean": true, "exec": true, "select": true, "session": true}
var lookupMethods = map[findCreateLibrary]map[string]bool{
	librarySequelize: {"findOne": true},
	libraryMongoose:  {"findOne": true, "exists": true},
	libraryMongodb:   {"findOne": true},
	libraryMikroOrm:  {"findOne": true},
}
var createMethods = map[findCreateLibrary]map[string]bool{
	librarySequelize: {"create": true},
	libraryMongoose:  {"create": true},
	libraryMongodb:   {"insertOne": true},
	libraryMikroOrm:  {"create": true, "insert": true},
}

// mikroTablesByChecker is the WeakMap of MikroORM tables per checker and class; the value stays nil where TypeScript
// caches undefined.
var mikroTablesByChecker = rule.NewKey[map[*ast.Node]*model.SchemaTable]("R-rel-orm-drizzle.mikroTablesByChecker")

func mikroDecorator(node *ast.Node, name string, context *rule.Context) *model.DecoratorCall {
	for _, decoratorNode := range perfanalysis.DecoratorsOf(node) {
		decorator := perfanalysis.DecoratorCall(decoratorNode)
		if decorator != nil && decorator.Name == name &&
			perfanalysis.DeclaredInPackage(context.FS(), decorator.Callee, context.Checker, ormresolverslibrary.MIKRO_ORM_PACKAGES) {
			return decorator
		}
	}
	return nil
}

// classUniqueKeys reads `@Unique({ properties: ['a', 'b'] })` on the class; false when the key is an expression or
// unreadable.
func classUniqueKeys(argument *ast.Node) ([]string, bool) {
	properties := perfanalysis.ObjectProperty(skipOuterExpressions(argument), "properties")
	if single, ok := perfanalysis.StringValue(properties); ok && single != "" {
		return []string{single}, true
	}
	if properties == nil || !ast.IsArrayLiteralExpression(properties) {
		return nil, false
	}
	names := []string{}
	for _, element := range properties.Elements() {
		name, ok := perfanalysis.StringValue(element)
		if !ok {
			return nil, false
		}
		names = append(names, name)
	}
	return names, true
}

// readMikroProperty reads one property's unique flags and returns its name when it is part of the primary key.
func readMikroProperty(table *model.SchemaTable, member *ast.Node, context *rule.Context) (string, bool) {
	if !ast.IsPropertyDeclaration(member) {
		return "", false
	}
	name, ok := perfanalysis.PropertyName(member)
	if !ok || name == "" {
		return "", false
	}
	property := mikroDecorator(member, "Property", context)
	var optionsArgument *ast.Node
	if property != nil && len(property.Args) > 0 {
		optionsArgument = skipOuterExpressions(property.Args[0])
	}
	optionUnique := perfanalysis.ObjectProperty(optionsArgument, "unique")
	// Only a literal `true` proves the column unique; a computed flag may be false at runtime.
	if optionUnique != nil && optionUnique.Kind != ast.KindTrueKeyword && optionUnique.Kind != ast.KindFalseKeyword {
		incomplete := false
		table.Complete = &incomplete
	}
	if mikroDecorator(member, "Unique", context) != nil || (optionUnique != nil && optionUnique.Kind == ast.KindTrueKeyword) {
		table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{
			Keys:   []model.SchemaIndexKey{{Column: name}},
			Unique: true,
		}))
	}
	if mikroDecorator(member, "PrimaryKey", context) != nil {
		return name, true
	}
	return "", false
}

// buildMikroTable reads the unique keys a MikroORM `@Entity()` class declares through `@PrimaryKey`, `@Unique` and
// `@Property({ unique: true })`. A base class or an unreadable `@Unique` leaves it incomplete.
func buildMikroTable(declaration *ast.Node, context *rule.Context) *model.SchemaTable {
	if declaration.Name() == nil || mikroDecorator(declaration, "Entity", context) == nil {
		return nil
	}
	where := perfanalysis.Location(declaration.Name())
	line, column := where.Line, where.Column
	table := schema.CreateTable(schema.TableInit{Name: declaration.Name().Text(), File: where.File, Line: &line, Column: &column})
	heritageClauses := declaration.AsClassDeclaration().HeritageClauses
	complete := heritageClauses == nil || len(heritageClauses.Nodes) == 0
	table.Complete = &complete
	for _, decoratorNode := range perfanalysis.DecoratorsOf(declaration) {
		decorator := perfanalysis.DecoratorCall(decoratorNode)
		if decorator == nil || decorator.Name != "Unique" ||
			!perfanalysis.DeclaredInPackage(context.FS(), decorator.Callee, context.Checker, ormresolverslibrary.MIKRO_ORM_PACKAGES) {
			continue
		}
		var keysArgument *ast.Node
		if len(decorator.Args) > 0 {
			keysArgument = decorator.Args[0]
		}
		if keys, ok := classUniqueKeys(keysArgument); ok {
			indexKeys := make([]model.SchemaIndexKey, 0, len(keys))
			for _, column := range keys {
				indexKeys = append(indexKeys, model.SchemaIndexKey{Column: column})
			}
			table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{Keys: indexKeys, Unique: true}))
		} else {
			incomplete := false
			table.Complete = &incomplete
		}
	}
	// Several `@PrimaryKey` properties form one composite key, not one unique key each.
	primaryKeys := []string{}
	for _, member := range declaration.Members() {
		if name, ok := readMikroProperty(table, member, context); ok {
			primaryKeys = append(primaryKeys, name)
		}
	}
	if len(primaryKeys) > 0 {
		indexKeys := make([]model.SchemaIndexKey, 0, len(primaryKeys))
		for _, column := range primaryKeys {
			indexKeys = append(indexKeys, model.SchemaIndexKey{Column: column})
		}
		table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{Keys: indexKeys, Unique: true, Primary: true}))
	}
	return table
}

func mikroTableOf(entity *ast.Node, context *rule.Context) *model.SchemaTable {
	symbol := perfanalysis.ResolvedSymbol(entity, context.Checker)
	if symbol == nil {
		return nil
	}
	var declaration *ast.Node
	for _, candidate := range symbol.Declarations {
		if ast.IsClassDeclaration(candidate) {
			declaration = candidate
			break
		}
	}
	if declaration == nil {
		return nil
	}
	// The decorators resolve through imports, which can change while this class's file does not.
	mikroTables := mikroTablesByChecker.InProgram(context.Program, func() map[*ast.Node]*model.SchemaTable {
		return map[*ast.Node]*model.SchemaTable{}
	})
	if _, known := mikroTables[declaration]; !known {
		mikroTables[declaration] = buildMikroTable(declaration, context)
	}
	return mikroTables[declaration]
}

// mikroTarget: `em.findOne(User, where)` names the entity first; `repo.findOne(where)` leaves it to the repository,
// which the receiver text stands for.
func mikroTarget(call *ast.Node, context *rule.Context) *modelTargetSite {
	args := append([]*ast.Node{}, tsx.Arguments(call)...)
	var first *ast.Node
	if len(args) > 0 {
		first = args[0]
	}
	namesEntity := first != nil && !ast.IsObjectLiteralExpression(skipOuterExpressions(first))
	if !namesEntity {
		receiver := tsx.Unreparse(tsx.Unreparse(call.Expression()).Expression())
		return &modelTargetSite{library: libraryMikroOrm, model: normalized(receiver), table: nil, args: args}
	}
	args = args[1:]
	table := mikroTableOf(first, context)
	name := normalized(first)
	if table != nil {
		name = table.Name
	}
	return &modelTargetSite{library: libraryMikroOrm, model: name, table: table, args: args}
}

// modelTarget is nil where TypeScript returns undefined.
func modelTarget(call *ast.Node, context *rule.Context) *modelTargetSite {
	access := tsx.Unreparse(call.Expression())
	receiver := tsx.Unreparse(access.Expression())
	args := append([]*ast.Node{}, tsx.Arguments(call)...)
	if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.SEQUELIZE_PACKAGES) {
		table := schemadrizzle.SequelizeTableOf(receiver, context.Checker)
		return &modelTargetSite{library: librarySequelize, model: tableNameOrText(table, receiver), table: table, args: args}
	}
	if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mongoose"}) {
		table := schemadrizzle.MongooseTableOf(receiver, context.Checker)
		return &modelTargetSite{library: libraryMongoose, model: tableNameOrText(table, receiver), table: table, args: args}
	}
	if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mongodb"}) {
		return &modelTargetSite{library: libraryMongodb, model: normalized(receiver), table: nil, args: args}
	}
	if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.MIKRO_ORM_PACKAGES) {
		return mikroTarget(call, context)
	}
	return nil
}

// tableNameOrText is `table?.name ?? normalized(node)`.
func tableNameOrText(table *model.SchemaTable, node *ast.Node) string {
	if table != nil {
		return table.Name
	}
	return normalized(node)
}

// isMethodCall is the type guard of the TS file: the call's expression is a property access.
func isMethodCall(call *ast.Node) bool {
	return ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression()))
}

// mongooseChainEnd: `User.findOne(filter).lean()`: the awaited end of the chain stands for the lookup.
func mongooseChainEnd(call *ast.Node) *ast.Node {
	current := call
	for {
		access := tsx.Parent(current)
		if !ast.IsPropertyAccessExpression(access) || !mongooseChain[access.Name().Text()] ||
			!ast.IsCallExpression(tsx.Parent(access)) {
			return current
		}
		current = tsx.Parent(access)
	}
}

// lookupFilter is the equality filter of a lookup; Sequelize nests it under `where` and a `lock` option (other than
// `lock: false`) already serializes the pair.
func lookupFilter(target *modelTargetSite, context *rule.Context) fieldValues {
	var first *ast.Node
	if len(target.args) > 0 {
		first = target.args[0]
	}
	if target.library != librarySequelize {
		return whereFields(skipOuterExpressions(first), context)
	}
	lock := optionProperty(first, "lock")
	if lock != nil && lock.Kind != ast.KindFalseKeyword {
		return nil
	}
	return whereFields(optionProperty(first, "where"), context)
}

func methodIn(methodsByLibrary map[findCreateLibrary]map[string]bool, method string) bool {
	for _, methods := range methodsByLibrary {
		if methods[method] {
			return true
		}
	}
	return false
}

// modelLookupOf is a Sequelize, Mongoose, MongoDB driver or MikroORM `findOne` by equality on literal fields; nil where
// TypeScript returns undefined.
func modelLookupOf(call *ast.Node, context *rule.Context) *lookupSite {
	if !isMethodCall(call) {
		return nil
	}
	method := tsx.Unreparse(call.Expression()).Name().Text()
	if !methodIn(lookupMethods, method) {
		return nil
	}
	target := modelTarget(call, context)
	if target == nil || !lookupMethods[target.library][method] {
		return nil
	}
	fields := lookupFilter(target, context)
	if fields == nil {
		return nil
	}
	lookupCall := call
	if target.library == libraryMongoose {
		lookupCall = mongooseChainEnd(call)
	}
	return &lookupSite{
		library: target.library,
		model:   string(target.library) + ":" + target.model,
		table:   target.table,
		call:    lookupCall,
		method:  method,
		fields:  fields,
	}
}

// modelCreationOf is a Sequelize or Mongoose `create`, a driver `insertOne` or a MikroORM `create`/`insert` of a
// literal; nil where TypeScript returns undefined.
func modelCreationOf(call *ast.Node, context *rule.Context) *creationSite {
	if !isMethodCall(call) {
		return nil
	}
	access := tsx.Unreparse(call.Expression())
	method := access.Name().Text()
	if !methodIn(createMethods, method) {
		return nil
	}
	target := modelTarget(call, context)
	if target == nil || !createMethods[target.library][method] {
		return nil
	}
	// MikroORM `create(Entity, data, { persist: false })` builds a detached entity and writes nothing.
	if target.library == libraryMikroOrm && len(target.args) > 1 {
		persist := optionProperty(target.args[1], "persist")
		if persist != nil && persist.Kind == ast.KindFalseKeyword {
			return nil
		}
	}
	var literal *ast.Node
	if len(target.args) > 0 {
		literal = skipOuterExpressions(target.args[0])
	}
	fields := objectFields(literal, plainValue)
	if fields == nil {
		return nil
	}
	return &creationSite{
		library: target.library,
		model:   string(target.library) + ":" + target.model,
		table:   target.table,
		node:    access.Name(),
		method:  method,
		fields:  fields,
	}
}
