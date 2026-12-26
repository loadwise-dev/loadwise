package migrations

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The operations of TypeORM, Sequelize and Knex schema-builder calls, and of raw SQL calls.

var (
	queryReceiver     = jsre.MustCompile(`queryrunner|sequelize|manager`, "i")
	rawReceiver       = jsre.MustCompile(`knex|schema|trx|transaction`, "i")
	sequelizeReceiver = jsre.MustCompile(`queryinterface`, "i")
	knexSchemaWord    = jsre.MustCompile(`\bschema\b`, "")
)

var knexSerialTypes = map[string]bool{"increments": true, "bigIncrements": true}

var knexIgnoredMethods = map[string]bool{
	"timestamps": true, "comment": true, "engine": true, "charset": true, "collate": true, "inherits": true,
}

var sequelizeConstraintTypes = map[string]string{
	"foreign key": "foreign", "unique": "unique", "check": "check", "primary key": "primary",
}

var typeormConstraintMethods = map[string]string{
	"createForeignKey": "foreign", "createForeignKeys": "foreign", "createUniqueConstraint": "unique",
	"createUniqueConstraints": "unique", "createPrimaryKey": "primary", "createCheckConstraint": "check",
	"createCheckConstraints": "check",
}

// constantArgument follows a `const` or a bound helper parameter to the expression it names, so
// `alterTable(TABLE, ...)` names its table like a literal does. Other expressions are returned as they are.
func constantArgument(node *ast.Node, bindings map[string]helperBinding) *ast.Node {
	value := unwrapExpression(node)
	for depth := 0; depth < 3 && value != nil && value.Kind == ast.KindIdentifier; depth++ {
		if bound, ok := bindings[value.Text()]; ok {
			value, bindings = unwrapExpression(bound.node), bound.bindings
			continue
		}
		declared := findDeclaration(value, value.Text())
		if declared == nil || isFunctionLike(declared) {
			return node
		}
		value = unwrapExpression(declared)
	}
	if value == nil {
		return node
	}
	return value
}

func (s *codeSource) typeormColumnFields(operation *migrationOperation, columnNode *ast.Node, dialect string) {
	column := unwrapExpression(columnNode)
	options := column
	if column != nil && column.Kind == ast.KindNewExpression {
		options = firstArgument(column)
	}
	if options == nil || options.Kind != ast.KindObjectLiteralExpression {
		operation.ColumnName, operation.DynamicDefinition = nullValue, true
		return
	}
	isNullable := propertyInitializer(options, "isNullable")
	isGenerated := propertyInitializer(options, "isGenerated")
	isPrimary := propertyInitializer(options, "isPrimary")
	defaultNode := propertyInitializer(options, "default")
	defaultText := nullValue
	if defaultNode != nil {
		defaultText = stringArgument(defaultNode)
	}
	generated := isTrueKeyword(isGenerated)
	operation.ColumnName = stringArgument(propertyInitializer(options, "name"))
	operation.NotNull = isTrueKeyword(isPrimary) || !isTrueKeyword(isNullable)
	operation.HasDefault = defaultNode != nil || generated
	switch {
	case defaultText.isString() && dialect == "postgres":
		operation.DefaultExpression = parseDefaultSQL(defaultText)
	case generated:
		name := "nextval"
		if stringArgument(propertyInitializer(options, "generationStrategy")).is("uuid") {
			name = "gen_random_uuid"
		}
		operation.DefaultExpression = functionCallDefault(name)
	default:
		operation.DefaultExpression = nil
	}
}

func typeormIndexes(indexNode *ast.Node) []*ast.Node {
	node := unwrapExpression(indexNode)
	switch {
	case node == nil:
		return nil
	case node.Kind == ast.KindArrayLiteralExpression:
		return node.Elements()
	}
	return []*ast.Node{node}
}

// typeormIndexesConcurrent: `new TableIndex({ isConcurrent: true })`, or an array of them for `createIndices`; every
// index in the call must be concurrent for the call to be.
func typeormIndexesConcurrent(indexNode *ast.Node) bool {
	indexes := typeormIndexes(indexNode)
	if len(indexes) == 0 {
		return false
	}
	for _, index := range indexes {
		unwrapped := unwrapExpression(index)
		options := unwrapped
		if unwrapped != nil && unwrapped.Kind == ast.KindNewExpression {
			options = firstArgument(unwrapped)
		}
		if options == nil || !hasTrueProperty([]*ast.Node{options}, "isConcurrent") {
			return false
		}
	}
	return true
}

func hasTrueProperty(arguments []*ast.Node, name string) bool {
	for _, argument := range arguments {
		if property := objectProperty(unwrapExpression(argument), name); property != nil && isTrueKeyword(property.Initializer()) {
			return true
		}
	}
	return false
}

func (s *codeSource) typeormBuilderOperations(call *ast.Node, method string, dialect string, bindings map[string]helperBinding) []*migrationOperation {
	first, second, third := argumentAt(call, 0), argumentAt(call, 1), argumentAt(call, 2)
	table := tableArgument(constantArgument(first, bindings))
	build := func(kind string) *migrationOperation { return s.builderOperation(call, kind, table) }
	single := func(operation *migrationOperation) []*migrationOperation { return []*migrationOperation{operation} }
	switch method {
	case "createTable":
		// `createTable(table, ifNotExist)`: with `true` the table may already have existed.
		operation := build("create-table")
		operation.CreateIfAbsent = isTrueKeyword(second)
		return single(operation)
	case "createIndex", "createIndices":
		operation := build("create-index")
		operation.Concurrent = typeormIndexesConcurrent(second)
		return single(operation)
	case "dropIndex", "dropIndices":
		operations := []*migrationOperation{}
		for _, index := range typeormIndexes(second) {
			operation := build("drop-index")
			operation.Index, operation.Concurrent = tableArgument(index), typeormIndexesConcurrent(index)
			operations = append(operations, operation)
		}
		return operations
	case "addColumn":
		operation := build("add-column")
		s.typeormColumnFields(operation, second, dialect)
		return single(operation)
	case "addColumns":
		operations := []*migrationOperation{}
		if second != nil && second.Kind == ast.KindArrayLiteralExpression {
			for _, column := range second.Elements() {
				operation := build("add-column")
				s.typeormColumnFields(operation, column, dialect)
				operations = append(operations, operation)
			}
		}
		return operations
	case "dropColumn":
		operation := build("drop-column")
		operation.ColumnName = stringArgument(second)
		return single(operation)
	case "dropColumns":
		return single(build("drop-column"))
	case "dropTable":
		return single(build("drop-table"))
	case "renameColumn":
		operation := build("rename-column")
		operation.ColumnName, operation.NewName = stringArgument(second), stringArgument(third)
		return single(operation)
	case "renameTable":
		operation := build("rename-table")
		operation.NewName = stringArgument(second)
		return single(operation)
	case "changeColumn":
		operation := build("alter-column-type")
		operation.ColumnName = stringArgument(second)
		return single(operation)
	}
	if constraintType, ok := typeormConstraintMethods[method]; ok {
		operation := build("add-constraint")
		operation.ConstraintType = someText(constraintType)
		return single(operation)
	}
	return nil
}

func (s *codeSource) sequelizeAttributeFields(operation *migrationOperation, attributesNode *ast.Node, dialect string) {
	attributes := unwrapExpression(attributesNode)
	if attributes == nil || attributes.Kind != ast.KindObjectLiteralExpression {
		operation.DynamicDefinition = true
		return
	}
	operation.NotNull = isFalseKeyword(propertyInitializer(attributes, "allowNull")) || isTrueKeyword(propertyInitializer(attributes, "primaryKey"))
	operation.Serial = isTrueKeyword(propertyInitializer(attributes, "autoIncrement"))
	operation.HasDefault, operation.DefaultExpression = s.describeBuilderDefault(propertyInitializer(attributes, "defaultValue"), dialect)
}

func (s *codeSource) sequelizeBuilderOperations(call *ast.Node, method string, dialect string, bindings map[string]helperBinding) []*migrationOperation {
	second, third := argumentAt(call, 1), argumentAt(call, 2)
	table := tableArgument(constantArgument(argumentAt(call, 0), bindings))
	build := func(kind string) *migrationOperation { return s.builderOperation(call, kind, table) }
	single := func(operation *migrationOperation) []*migrationOperation { return []*migrationOperation{operation} }
	var rest []*ast.Node
	if arguments := call.Arguments(); len(arguments) > 1 {
		rest = arguments[1:]
	}
	switch method {
	case "createTable":
		return single(build("create-table"))
	case "addIndex", "removeIndex":
		kind := "create-index"
		if method == "removeIndex" {
			kind = "drop-index"
		}
		operation := build(kind)
		operation.Concurrent = hasTrueProperty(rest, "concurrently")
		return single(operation)
	case "addColumn":
		operation := build("add-column")
		operation.ColumnName = stringArgument(second)
		s.sequelizeAttributeFields(operation, third, dialect)
		return single(operation)
	case "removeColumn":
		operation := build("drop-column")
		operation.ColumnName = stringArgument(second)
		return single(operation)
	case "renameColumn":
		operation := build("rename-column")
		operation.ColumnName, operation.NewName = stringArgument(second), stringArgument(third)
		return single(operation)
	case "dropTable":
		return single(build("drop-table"))
	case "renameTable":
		operation := build("rename-table")
		operation.NewName = stringArgument(second)
		return single(operation)
	case "changeColumn":
		columnName := stringArgument(second)
		change := build("alter-column-type")
		change.ColumnName = columnName
		operations := single(change)
		attributes := &migrationOperation{}
		s.sequelizeAttributeFields(attributes, third, dialect)
		if attributes.NotNull {
			setNotNull := build("set-not-null")
			setNotNull.ColumnName = columnName
			operations = append(operations, setNotNull)
		}
		return operations
	case "addConstraint":
		constraintType := "other"
		if kind := stringArgument(propertyInitializer(unwrapExpression(second), "type")); kind.isString() {
			if known, ok := sequelizeConstraintTypes[jskit.ToLowerCase(kind.value)]; ok {
				constraintType = known
			}
		}
		operation := build("add-constraint")
		operation.ConstraintType = someText(constraintType)
		return single(operation)
	case "bulkInsert", "bulkUpdate", "bulkDelete":
		return single(build("data"))
	}
	return nil
}

func isChainCall(node *ast.Node) bool {
	return node.Kind == ast.KindCallExpression && node.Expression().Kind == ast.KindPropertyAccessExpression
}

func chainMethod(call *ast.Node) string {
	return call.Expression().AsPropertyAccessExpression().Name().Text()
}

// callChain is the method chain of `t.string('c').notNullable().defaultTo(...)`, root call first.
func callChain(call *ast.Node) ([]*ast.Node, *ast.Node) {
	chain := []*ast.Node{}
	current := call
	for isChainCall(current) {
		chain = append([]*ast.Node{current}, chain...)
		current = current.Expression().Expression()
	}
	return chain, current
}

func (s *codeSource) knexInlineConstraints(chain []*ast.Node, table text) []*migrationOperation {
	operations := []*migrationOperation{}
	for _, call := range chain[1:] {
		switch method := chainMethod(call); method {
		case "index":
			operations = append(operations, s.builderOperation(call, "create-index", table))
		case "unique", "references":
			operation := s.builderOperation(call, "add-constraint", table)
			operation.ConstraintType = someText("foreign")
			if method == "unique" {
				operation.ConstraintType = someText("unique")
			}
			operations = append(operations, operation)
		}
	}
	return operations
}

func (s *codeSource) knexColumnOperations(chain []*ast.Node, table text, dialect string) []*migrationOperation {
	rootCall := chain[0]
	methods := make([]string, len(chain))
	for index, call := range chain {
		methods[index] = chainMethod(call)
	}
	rootMethod := methods[0]
	build := func(kind string) *migrationOperation { return s.builderOperation(rootCall, kind, table) }
	single := func(operation *migrationOperation) []*migrationOperation { return []*migrationOperation{operation} }
	constraint := func(constraintType string) []*migrationOperation {
		operation := build("add-constraint")
		operation.ConstraintType = someText(constraintType)
		return single(operation)
	}
	columnName := stringArgument(argumentAt(rootCall, 0))
	switch rootMethod {
	case "index":
		return single(build("create-index"))
	case "unique":
		return constraint("unique")
	case "primary":
		return constraint("primary")
	case "foreign":
		return constraint("foreign")
	case "dropColumn", "dropColumns":
		operations := []*migrationOperation{}
		for _, argument := range rootCall.Arguments() {
			operation := build("drop-column")
			operation.ColumnName = stringArgument(argument)
			operations = append(operations, operation)
		}
		return operations
	case "renameColumn":
		operation := build("rename-column")
		operation.ColumnName, operation.NewName = columnName, stringArgument(argumentAt(rootCall, 1))
		return single(operation)
	case "dropNullable":
		operation := build("set-not-null")
		operation.ColumnName = columnName
		return single(operation)
	case "dropIndex":
		operation := build("drop-index")
		operation.Index = stringArgument(argumentAt(rootCall, 1))
		return single(operation)
	case "setNullable", "dropForeign", "dropUnique", "dropPrimary":
		operation := build("alter-table-other")
		operation.Subtype = someText(rootMethod)
		return single(operation)
	}
	if knexIgnoredMethods[rootMethod] || !columnName.isString() {
		return nil
	}
	if slices.Contains(methods, "alter") {
		change := build("alter-column-type")
		change.ColumnName = columnName
		operations := single(change)
		if slices.Contains(methods, "notNullable") {
			setNotNull := build("set-not-null")
			setNotNull.ColumnName = columnName
			operations = append(operations, setNotNull)
		}
		return append(operations, s.knexInlineConstraints(chain, table)...)
	}
	operation := build("add-column")
	operation.ColumnName = columnName
	operation.NotNull = slices.Contains(methods, "notNullable") || slices.Contains(methods, "primary")
	operation.Serial = knexSerialTypes[rootMethod]
	for _, call := range chain {
		if chainMethod(call) == "defaultTo" {
			operation.HasDefault, operation.DefaultExpression = s.describeBuilderDefault(argumentAt(call, 0), dialect)
			break
		}
	}
	return append(single(operation), s.knexInlineConstraints(chain, table)...)
}

func (s *codeSource) knexAlterTableOperations(call *ast.Node, dialect string, bindings map[string]helperBinding) []*migrationOperation {
	table := stringArgument(constantArgument(argumentAt(call, 0), bindings))
	callback := argumentAt(call, 1)
	if !isFunctionLike(callback) || len(tsx.Parameters(callback)) == 0 {
		return nil
	}
	builderName := s.nodeText(tsx.Parameters(callback)[0].Name())
	operations := []*migrationOperation{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindCallExpression && node.Parent.Kind != ast.KindPropertyAccessExpression {
			chain, root := callChain(node)
			if len(chain) > 0 && isNamedIdentifier(root, builderName) {
				operations = append(operations, s.knexColumnOperations(chain, table, dialect)...)
				return
			}
		}
		forEachChild(node, visit)
	}
	if body := callback.Body(); body != nil {
		visit(body)
	}
	return operations
}

func (s *codeSource) knexSchemaOperations(call *ast.Node, method string, dialect string, bindings map[string]helperBinding) []*migrationOperation {
	table := stringArgument(constantArgument(argumentAt(call, 0), bindings))
	single := func(operation *migrationOperation) []*migrationOperation { return []*migrationOperation{operation} }
	switch method {
	case "createTable":
		return single(s.builderOperation(call, "create-table", table))
	case "createTableIfNotExists":
		operation := s.builderOperation(call, "create-table", table)
		operation.CreateIfAbsent = true
		return single(operation)
	case "alterTable", "table":
		return s.knexAlterTableOperations(call, dialect, bindings)
	case "dropTable", "dropTableIfExists":
		return single(s.builderOperation(call, "drop-table", table))
	case "renameTable":
		operation := s.builderOperation(call, "rename-table", table)
		operation.NewName = stringArgument(argumentAt(call, 1))
		return single(operation)
	}
	return nil
}

func isRawSQLCall(method string, receiverText string, context *unitContext) bool {
	if context.framework == "mikro-orm" && mikroOrmSQLMethods[method] {
		return receiverText == "this"
	}
	isFirstParameter := context.hasFirstParameter && receiverText == context.firstParameter
	switch method {
	case "query":
		return queryReceiver.Test(receiverText) || isFirstParameter
	case "raw":
		return rawReceiver.Test(receiverText) || isFirstParameter
	}
	return false
}

func (s *codeSource) rawSQLOperations(call *ast.Node, context *unitContext) ([]*migrationOperation, error) {
	if len(call.Arguments()) == 0 {
		return nil, nil
	}
	built := s.sqlFromExpression(call.Arguments()[0], 0, context.bindings)
	if built == nil {
		return nil, nil
	}
	extraction, err := extractMappedSQLText(built.sql, context.dialect, context.fileName, s.offsetMapper(built))
	if err != nil {
		return nil, err
	}
	return extraction.operations, nil
}

func (s *codeSource) builderOperations(call *ast.Node, method string, receiverText string, context *unitContext) []*migrationOperation {
	isFirstParameter := context.hasFirstParameter && receiverText == context.firstParameter
	switch {
	case context.framework == "typeorm" && (queryReceiver.Test(receiverText) || isFirstParameter):
		return s.typeormBuilderOperations(call, method, context.dialect, context.bindings)
	case context.framework == "sequelize" && (sequelizeReceiver.Test(receiverText) || isFirstParameter):
		return s.sequelizeBuilderOperations(call, method, context.dialect, context.bindings)
	case context.framework == "knex" && knexSchemaWord.Test(receiverText):
		return s.knexSchemaOperations(call, method, context.dialect, context.bindings)
	}
	return nil
}
