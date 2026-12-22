// MikroORM list reads with no projection: `em.find(Entity, where)` or `em.findAll(Entity)` without
// `fields` or `exclude`, for an entity with large properties.
package collectionslist

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Compiled once; the pattern text is the TypeScript one.
var mikroOrmPackage = jsre.MustCompile(`^(?:@mikro-orm/.+|@medusajs/framework/mikro-orm(?:/.+)?)$`, "")

const mikroOrmOwner = "MikroORM"

// Where the options argument sits: `find(entity, where, options)`, `findAll(entity, options)`.
var optionsIndex = map[string]int{"find": 2, "findAll": 1}

// Type names as written in `type: '...'`, compared lowercase.
var wideTypeNames = jskit.SetOf(
	"json",
	"jsonb",
	"text",
	"blob",
	"uint8array",
	"jsontype",
	"texttype",
	"blobtype",
	"uint8arraytype",
)
var wideTypeClasses = jskit.SetOf("JsonType", "TextType", "BlobType", "Uint8ArrayType")

// `types.json` or its alias `t.json`, and the `p.json()` builders of defineEntity.
var typeMaps = jskit.SetOf("types", "t")
var wideTypeKeys = jskit.SetOf("json", "text", "blob", "uint8array")
var wideColumnTypes = jskit.SetOf(
	"json",
	"jsonb",
	"text",
	"mediumtext",
	"longtext",
	"blob",
	"mediumblob",
	"longblob",
	"bytea",
)

// Properties that pick one row; `id` and `_id` count even when the entity's keys cannot be read.
var keyDecorators = jskit.SetOf("PrimaryKey", "SerializedPrimaryKey", "Unique")
var keyModifiers = jskit.SetOf("primary", "unique")
var conventionalKeys = []string{"id", "_id"}

const mikroOrmFix = "Add `fields` with only the fields the list needs (or `exclude` for the large ones, or mark them `lazy`)"

// entityShape is an entity's large eagerly loaded properties, and the properties that identify one row.
type entityShape struct {
	wide []model.SchemaColumn
	keys map[string]bool
}

func newShape() *entityShape {
	keys := map[string]bool{}
	for _, key := range conventionalKeys {
		keys[key] = true
	}
	return &entityShape{wide: []model.SchemaColumn{}, keys: keys}
}

// mikroImport is the name an identifier imports from a MikroORM package, whether or not its types are installed.
func mikroImport(name *ast.Node, typeChecker *checker.Checker) (string, bool) {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	declaration := symbol.Declarations[0]
	if !ast.IsImportSpecifier(declaration) {
		return "", false
	}
	specifier := tsx.Parent(tsx.Parent(tsx.Parent(declaration))).ModuleSpecifier()
	if !ast.IsStringLiteral(specifier) || !mikroOrmPackage.Test(specifier.Text()) {
		return "", false
	}
	imported := declaration.PropertyName()
	if imported == nil {
		imported = declaration.Name()
	}
	return imported.Text(), true
}

// wideTypeValue: `JsonType`, `new JsonType()`, `types.json` or `'json'` -> the large type it names.
func wideTypeValue(value *ast.Node, typeChecker *checker.Checker) (string, bool) {
	typeNode := skipOuterExpressions(value)
	if typeNode == nil {
		return "", false
	}
	if text, ok := perfanalysis.StringValue(typeNode); ok {
		if wideTypeNames[jskit.ToLowerCase(text)] {
			return text, true
		}
		return "", false
	}
	constructed := typeNode
	if ast.IsNewExpression(typeNode) {
		constructed = skipOuterExpressions(tsx.Unreparse(typeNode.Expression()))
	}
	if ast.IsIdentifier(constructed) {
		if imported, ok := mikroImport(constructed, typeChecker); ok && wideTypeClasses[imported] {
			return imported, true
		}
		return "", false
	}
	if ast.IsPropertyAccessExpression(typeNode) {
		receiver := tsx.Unreparse(typeNode.Expression())
		if ast.IsIdentifier(receiver) {
			imported, _ := mikroImport(receiver, typeChecker)
			if typeMaps[imported] && wideTypeKeys[typeNode.Name().Text()] {
				return typeNode.Name().Text(), true
			}
		}
	}
	return "", false
}

func isTrue(value *ast.Node) bool {
	return value != nil && skipOuterExpressions(value).Kind == ast.KindTrueKeyword
}

func isFalse(value *ast.Node) bool {
	return value != nil && skipOuterExpressions(value).Kind == ast.KindFalseKeyword
}

func hasSpreadAssignment(options *ast.Node) bool {
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) {
			return true
		}
	}
	return false
}

// wideOptionsType: `{ type: 'json' }` or `{ columnType: 'text' }` on a stored, eagerly loaded scalar property.
func wideOptionsType(options *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if hasSpreadAssignment(options) {
		return "", false
	}
	if isTrue(optionValue(options, "lazy")) || isFalse(optionValue(options, "persist")) {
		return "", false
	}
	for _, name := range []string{"formula", "kind", "reference", "entity"} {
		if optionValue(options, name) != nil {
			return "", false
		}
	}
	if columnType, ok := perfanalysis.StringValue(optionValue(options, "columnType")); ok {
		if wideColumnTypes[jskit.ToLowerCase(columnType)] {
			return columnType, true
		}
		return "", false
	}
	return wideTypeValue(optionValue(options, "type"), typeChecker)
}

func isKeyOptions(options *ast.Node) bool {
	return isTrue(optionValue(options, "primary")) || isTrue(optionValue(options, "unique"))
}

// classShape: `@Property({ type: 'json' }) payload` in an `@Entity()` class, and its `@PrimaryKey()` and
// `@Unique()` properties.
func classShape(entity *ast.Node, typeChecker *checker.Checker) *entityShape {
	isEntity := false
	for _, decorator := range perfanalysis.DecoratorsOf(entity) {
		call := perfanalysis.DecoratorCall(decorator)
		if call == nil || !ast.IsIdentifier(call.Callee) {
			continue
		}
		if imported, ok := mikroImport(call.Callee, typeChecker); ok && imported == "Entity" {
			isEntity = true
			break
		}
	}
	if !isEntity {
		return nil
	}
	shape := newShape()
	for _, member := range entity.Members() {
		if !ast.IsPropertyDeclaration(member) {
			continue
		}
		name, ok := perfanalysis.PropertyName(member)
		if !ok || name == "" {
			continue
		}
		for _, decorator := range perfanalysis.DecoratorsOf(member) {
			recordPropertyDecorator(shape, name, decorator, typeChecker)
		}
	}
	return shape
}

// recordPropertyDecorator adds what one decorator says about the property name: a key, or a wide column.
func recordPropertyDecorator(shape *entityShape, name string, decorator *ast.Node, typeChecker *checker.Checker) {
	call := perfanalysis.DecoratorCall(decorator)
	imported, hasImport := "", false
	if call != nil && ast.IsIdentifier(call.Callee) {
		imported, hasImport = mikroImport(call.Callee, typeChecker)
	}
	var literal *ast.Node
	if call != nil && len(call.Args) > 0 {
		if options := skipOuterExpressions(call.Args[0]); options != nil && ast.IsObjectLiteralExpression(options) {
			literal = options
		}
	}
	if hasImport && keyDecorators[imported] {
		shape.keys[name] = true
	}
	if !hasImport || imported != "Property" || literal == nil {
		return
	}
	if isKeyOptions(literal) {
		shape.keys[name] = true
	}
	if columnType, ok := wideOptionsType(literal, typeChecker); ok && columnType != "" {
		shape.wide = append(shape.wide, wideColumn(name, columnType))
	}
}

// builderRead is what readBuilder finds: the large type a defineEntity builder declares ("" when none), and whether
// it is a key.
type builderRead struct {
	columnType string
	key        bool
}

// readBuilder: `p.json<Meta>().nullable()` in defineEntity: the large type it declares, and whether it is a key.
func readBuilder(value *ast.Node, builderNames map[string]bool) *builderRead {
	calls := []*ast.Node{}
	current := skipOuterExpressions(value)
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(tsx.Unreparse(current.Expression())) {
		calls = append([]*ast.Node{current}, calls...)
		current = skipOuterExpressions(tsx.Unreparse(tsx.Unreparse(current.Expression()).Expression()))
	}
	if len(calls) == 0 || !ast.IsIdentifier(current) || !builderNames[current.Text()] {
		return nil
	}
	builder, modifiers := calls[0], calls[1:]
	method, _ := perfanalysis.CalleeName(builder)
	unloaded := false
	for _, modifier := range modifiers {
		name, _ := perfanalysis.CalleeName(modifier)
		arguments := tsx.Arguments(modifier)
		if name == "lazy" || name == "formula" || (name == "persist" && len(arguments) > 0 && isFalse(arguments[0])) {
			unloaded = true
			break
		}
	}
	key := false
	for _, modifier := range modifiers {
		name, _ := perfanalysis.CalleeName(modifier)
		if keyModifiers[name] {
			key = true
			break
		}
	}
	read := &builderRead{key: key}
	if !unloaded && wideTypeKeys[method] {
		read.columnType = method
	}
	return read
}

// schemaPropertiesOf is the `properties` of an EntitySchema or defineEntity: an object, or `(p) => ({ ... })`.
func schemaPropertiesOf(options *ast.Node, typeChecker *checker.Checker) (properties *ast.Node, builderNames map[string]bool) {
	properties = skipOuterExpressions(optionValue(options, "properties"))
	builderNames = map[string]bool{}
	if properties != nil && ast.IsArrowFunction(properties) && !ast.IsBlock(properties.Body()) {
		parameters := tsx.Parameters(properties)
		if len(parameters) > 0 && ast.IsIdentifier(parameters[0].Name()) {
			builderNames[parameters[0].Name().Text()] = true
		}
		properties = skipOuterExpressions(properties.Body())
	}
	if properties == nil || !ast.IsObjectLiteralExpression(properties) {
		return nil, nil
	}
	for _, element := range properties.Properties() {
		if !ast.IsPropertyAssignment(element) {
			continue
		}
		root := skipOuterExpressions(tsx.Unreparse(element.Initializer()))
		for ast.IsCallExpression(root) && ast.IsPropertyAccessExpression(tsx.Unreparse(root.Expression())) {
			root = skipOuterExpressions(tsx.Unreparse(tsx.Unreparse(root.Expression()).Expression()))
		}
		if ast.IsIdentifier(root) {
			if imported, ok := mikroImport(root, typeChecker); ok && imported == "p" {
				builderNames[root.Text()] = true
			}
		}
	}
	return properties, builderNames
}

// schemaShape: `new EntitySchema({ properties: { body: { type: 'text' } } })` or
// `defineEntity({ properties: { meta: p.json() } })`.
func schemaShape(definition *ast.Node, typeChecker *checker.Checker) *entityShape {
	if !ast.IsNewExpression(definition) && !ast.IsCallExpression(definition) {
		return nil
	}
	callee := skipOuterExpressions(tsx.Unreparse(definition.Expression()))
	factory, hasFactory := "", false
	if ast.IsIdentifier(callee) {
		factory, hasFactory = mikroImport(callee, typeChecker)
	}
	expected := "defineEntity"
	if ast.IsNewExpression(definition) {
		expected = "EntitySchema"
	}
	var options *ast.Node
	if arguments := tsx.Arguments(definition); len(arguments) > 0 {
		options = skipOuterExpressions(arguments[0])
	}
	if !hasFactory || factory != expected || options == nil || !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	properties, builderNames := schemaPropertiesOf(options, typeChecker)
	if properties == nil {
		return nil
	}
	shape := newShape()
	for _, element := range properties.Properties() {
		name, ok := perfanalysis.PropertyName(element)
		if !ok || name == "" || !ast.IsPropertyAssignment(element) {
			continue
		}
		value := skipOuterExpressions(tsx.Unreparse(element.Initializer()))
		var read *builderRead
		if ast.IsObjectLiteralExpression(value) {
			columnType, _ := wideOptionsType(value, typeChecker)
			read = &builderRead{columnType: columnType, key: isKeyOptions(value)}
		} else {
			read = readBuilder(value, builderNames)
		}
		if read != nil && read.key {
			shape.keys[name] = true
		}
		if read != nil && read.columnType != "" {
			shape.wide = append(shape.wide, wideColumn(name, read.columnType))
		}
	}
	return shape
}

func entityShapeOf(entity *ast.Node, typeChecker *checker.Checker) *entityShape {
	value := skipOuterExpressions(entity)
	if value == nil || (!ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value)) {
		return nil
	}
	definition := perfanalysis.InitializerOf(value, typeChecker)
	if definition == nil {
		return nil
	}
	if ast.IsClassDeclaration(definition) {
		return classShape(definition, typeChecker)
	}
	return schemaShape(definition, typeChecker)
}

// filtersOneRow: `{ id: 1 }` or `{ email: { $eq: email } }` on a key, or a bare primary key value, picks one row;
// `{ id: { $in: ids } }` does not.
func filtersOneRow(where *ast.Node, keys map[string]bool) bool {
	filter := skipOuterExpressions(where)
	if filter == nil {
		return false
	}
	if ast.IsNumericLiteral(filter) || ast.IsStringLiteralLike(filter) {
		return true
	}
	if !ast.IsObjectLiteralExpression(filter) {
		return false
	}
	for _, property := range filter.Properties() {
		name, hasName := perfanalysis.PropertyName(property)
		var value *ast.Node
		if hasName && keys[name] {
			value = optionValue(filter, name)
		}
		if value == nil {
			continue
		}
		if ast.IsArrayLiteralExpression(value) {
			continue
		}
		if !ast.IsObjectLiteralExpression(value) {
			return true
		}
		properties := value.Properties()
		if len(properties) == 1 {
			if first, ok := perfanalysis.PropertyName(properties[0]); ok && first == "$eq" {
				return true
			}
		}
	}
	return false
}

func isMikroOrmReceiver(access *ast.Node, typeChecker *checker.Checker) bool {
	if owner := relcore.MethodOwner(access.Name(), typeChecker); owner != nil && *owner == mikroOrmOwner {
		return true
	}
	owner := relcore.DeclaredMikroOrmOwner(tsx.Unreparse(access.Expression()), typeChecker, nil)
	return owner != nil && *owner == mikroOrmOwner
}

// MikroOrmWideList returns nil when the call is not a wide MikroORM list read.
func MikroOrmWideList(call *ast.Node, access *ast.Node, checker *checker.Checker) *WideList {
	method := access.Name().Text()
	index, known := optionsIndex[method]
	if !known || !isMikroOrmReceiver(access, checker) {
		return nil
	}
	arguments := tsx.Arguments(call)
	var options *ast.Node
	if index < len(arguments) {
		options = skipOuterExpressions(arguments[index])
	}
	if options != nil && !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	if options != nil && hasSpreadAssignment(options) {
		return nil
	}
	if options != nil && (optionValue(options, "fields") != nil || optionValue(options, "exclude") != nil) {
		return nil
	}
	if options != nil && isQuietLimit(optionValue(options, "limit")) {
		return nil
	}
	if readsOneRow(call) {
		return nil
	}
	var entity *ast.Node
	if len(arguments) > 0 {
		entity = arguments[0]
	}
	shape := entityShapeOf(entity, checker)
	if shape == nil || len(shape.wide) == 0 {
		return nil
	}
	var where *ast.Node
	if method == "find" {
		if len(arguments) > 1 {
			where = arguments[1]
		}
	} else if options != nil {
		where = optionValue(options, "where")
	}
	if filtersOneRow(where, shape.keys) {
		return nil
	}
	return &WideList{Query: call, Node: access.Name(), Label: method + "()", Columns: shape.wide, Fix: mikroOrmFix}
}
