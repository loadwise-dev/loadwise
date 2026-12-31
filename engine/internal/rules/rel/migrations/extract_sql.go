package migrations

import (
	"errors"
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// The operations of a migration's SQL text.

type sqlExtraction struct {
	operations     []*migrationOperation
	statementCount int
}

// createOperation sets the defaults every extracted operation starts from.
func createOperation(kind string, file string) *migrationOperation {
	return &migrationOperation{Kind: kind, File: file, Table: nullValue, ColumnName: nullValue, SQL: nullValue}
}

func (o *migrationOperation) place(position sourcePosition) {
	o.Line, o.Column = position.line, position.column
}

// offsetMapper is OffsetMapper: a UTF-16 offset in the extracted SQL text to a file position.
type offsetMapper func(charOffset int) sourcePosition

// extractSQLText is extractSqlText with the default offset mapper (a .sql file maps one to one).
func extractSQLText(sqlText string, dialect string, file string) (sqlExtraction, error) {
	return extractMappedSQLText(sqlText, dialect, file, nil)
}

// extractMappedSQLText is extractSqlText; a nil mapOffset is the default mapper of the text.
func extractMappedSQLText(sqlText string, dialect string, file string, mapOffset offsetMapper) (sqlExtraction, error) {
	text := strings.TrimPrefix(sqlText, "\uFEFF")
	if mapOffset == nil {
		mapOffset = newSourceText(text).position
	}
	switch dialect {
	case "mysql":
		return extractMysql(text, file, mapOffset), nil
	case "sqlite":
		return extractSqlite(text, file, mapOffset), nil
	case "sqlserver":
		return extractSqlServer(text, file, mapOffset), nil
	}
	return extractPostgres(text, file, mapOffset)
}

// sqlFileInTransaction: Prisma sends a multi-statement file as one implicit transaction; the Drizzle migrator wraps
// every file in one.
func sqlFileInTransaction(framework string, statementCount int) bool {
	if framework == "prisma" {
		return statementCount > 1
	}
	return framework == "drizzle"
}

// postgresStatement is the PgStatement of pg-parser.ts with UTF-16 offsets and the tree in JSON.parse key order.
type postgresStatement struct {
	inDo  bool
	node  any
	kind  string
	start int
	text  string
	err   *parseError
}

func parsePostgresStatements(source *sourceText) ([]postgresStatement, error) {
	if err := pgquery.Load(); err != nil {
		return nil, rule.Unsupported("the PostgreSQL parser does not load: %v", err)
	}
	statements := []postgresStatement{}
	for _, statementRange := range sql.SplitPostgresStatements(source.text) {
		chunk := source.text[statementRange.Start:statementRange.End]
		statement := postgresStatement{start: source.charOffset(statementRange.Start), text: chunk}
		tree, failure := pgquery.ParseSync(chunk)
		var parsed any
		if failure == nil {
			var err error
			if parsed, err = jskit.JSONParse(tree); err != nil {
				return nil, err
			}
			stmts, isList := field(parsed, "stmts").([]any)
			if !isList || len(stmts) != 1 {
				failure = errors.New("Expected one statement, found " + jskit.NumberToString(float64(len(stmts))) + ".")
			} else {
				statement.node = field(stmts[0], "stmt")
				statement.kind, _ = firstKey(statement.node)
			}
		}
		if failure != nil {
			offset := 0
			var sqlError *pgquery.SqlError
			if errors.As(failure, &sqlError) {
				offset = max(0, min(sqlError.Cursor, jskit.Length(chunk)))
			}
			position := source.position(statement.start + offset)
			statement.node, statement.kind = nil, ""
			statement.err = &parseError{Message: failure.Error(), Line: position.line, Column: position.column}
		}
		statements = append(statements, statement)
	}
	return statements, nil
}

// pgAccessExclusiveLock: PostgreSQL's parser emits AccessExclusiveLock (including the default LOCK mode) as lock ID 8.
const pgAccessExclusiveLock = 8

var dataStatements = map[string]bool{
	"InsertStmt": true, "UpdateStmt": true, "DeleteStmt": true, "SelectStmt": true, "CopyStmt": true, "MergeStmt": true,
}

var constraintTypes = map[string]string{
	"CONSTR_FOREIGN": "foreign", "CONSTR_CHECK": "check", "CONSTR_UNIQUE": "unique", "CONSTR_PRIMARY": "primary",
	"CONSTR_EXCLUSION": "exclusion",
}

// unplaced is an operation before its line and column are known, with the parser location of its command.
type unplaced struct {
	operation *migrationOperation
	location  any
}

func stringValue(node any) text {
	return nullableText(field(node, "String", "sval"))
}

func lastName(list []any) text {
	return stringValue(last(list, 1))
}

func (o *migrationOperation) setRelation(relation any) {
	o.Table = nullableText(field(relation, "relname"))
	o.TableSchema = optionalText(field(relation, "schemaname"))
}

func relationIdentity(relation any) *tableIdentity {
	return &tableIdentity{Table: nullableText(field(relation, "relname")), TableSchema: optionalText(field(relation, "schemaname"))}
}

func objectNames(object any) []droppedIndex {
	list := items(field(object, "List", "items"))
	name := lastName(list)
	if !name.truthy() {
		return nil
	}
	schema := stringValue(last(list, 2))
	if !schema.isString() {
		schema = text{}
	}
	return []droppedIndex{{Name: name, Schema: schema}}
}

var serialType = jsre.MustCompile(`^(?:small|big)?serial[248]?$`, "")

func describeType(typeName any) *columnType {
	if typeName == nil {
		return nil
	}
	names := items(field(typeName, "names"))
	described := &columnType{Name: lastName(names), schema: typeSchema(names), Modifiers: []*number{}}
	for _, modifier := range items(field(typeName, "typmods")) {
		if value, ok := field(modifier, "A_Const", "ival", "ival").(float64); ok {
			described.Modifiers = append(described.Modifiers, &number{set: true, value: value})
		} else {
			described.Modifiers = append(described.Modifiers, nil)
		}
	}
	described.Array = len(items(field(typeName, "arrayBounds"))) > 0
	return described
}

func notNullColumnOfCheck(expression any) text {
	test := field(expression, "NullTest")
	if test == nil || field(test, "nulltesttype") != "IS_NOT_NULL" {
		return nullValue
	}
	fields := items(field(test, "arg", "ColumnRef", "fields"))
	if len(fields) != 1 {
		return nullValue
	}
	return stringValue(fields[0])
}

func contype(constraint any) string {
	kind, _ := stringOf(field(constraint, "contype"))
	return kind
}

// isNotEnforced: attribute nodes such as NOT ENFORCED trail the constraint they modify, up to the next real constraint.
func isNotEnforced(constraints []any, constraintIndex int) bool {
	for _, attribute := range constraints[constraintIndex+1:] {
		kind := contype(attribute)
		if kind == "CONSTR_ATTR_NOT_ENFORCED" {
			return true
		}
		if !strings.HasPrefix(kind, "CONSTR_ATTR_") {
			return false
		}
	}
	return false
}

func (o *migrationOperation) describeColumnDefinition(definition any) {
	constraints := []any{}
	for _, constraint := range items(field(definition, "constraints")) {
		if inner := field(constraint, "Constraint"); truthy(inner) {
			constraints = append(constraints, inner)
		}
	}
	var defaultConstraint any
	for _, constraint := range constraints {
		if contype(constraint) == "CONSTR_DEFAULT" {
			defaultConstraint = constraint
			break
		}
	}
	o.Type = describeType(field(definition, "typeName"))
	var inline []inlineConstraint
	for index, constraint := range constraints {
		constraintType := constraintTypes[contype(constraint)]
		if constraintType != "foreign" && constraintType != "check" && constraintType != "unique" && constraintType != "primary" {
			continue
		}
		if isNotEnforced(constraints, index) {
			continue
		}
		inline = append(inline, inlineConstraint{
			ConstraintType: constraintType,
			ConstraintName: nullableText(field(constraint, "conname")),
			NotValid:       truthy(field(constraint, "skip_validation")),
		})
	}
	o.ColumnName = optionalText(field(definition, "colname"))
	for _, constraint := range constraints {
		switch contype(constraint) {
		case "CONSTR_NOTNULL", "CONSTR_PRIMARY":
			o.NotNull = true
		case "CONSTR_IDENTITY":
			o.Identity = true
		case "CONSTR_GENERATED":
			// PostgreSQL 18 defaults to virtual when the storage keyword is omitted.
			o.GeneratedStored = field(constraint, "generated_kind") == "s"
			o.generatedVirtual = field(constraint, "generated_kind") == "v"
		}
	}
	o.HasDefault = defaultConstraint != nil
	if expression := field(defaultConstraint, "raw_expr"); expression != nil {
		o.DefaultExpression = newDefaultExpression(expression)
	}
	typeName := ""
	if o.Type != nil {
		typeName = o.Type.Name.or("")
	}
	o.Serial = serialType.Test(typeName)
	o.InlineConstraints = inline
}

func (o *migrationOperation) describeConstraint(constraint any) {
	kind := contype(constraint)
	o.ConstraintType = someText("other")
	if mapped, ok := constraintTypes[kind]; ok {
		o.ConstraintType = someText(mapped)
	}
	o.ConstraintName = nullableText(field(constraint, "conname"))
	o.NotValid = truthy(field(constraint, "skip_validation"))
	o.UsingIndex = truthy(field(constraint, "indexname"))
	o.CheckNotNullColumn = nullValue
	if kind == "CONSTR_CHECK" {
		o.CheckNotNullColumn = notNullColumnOfCheck(field(constraint, "raw_expr"))
	} else if kind == "CONSTR_NOTNULL" {
		o.ConstraintType = someText("not-null")
		o.ColumnName = lastName(items(field(constraint, "keys")))
	}
}

var storageCommands = map[string]string{
	"AT_SetUnLogged":     "SET UNLOGGED",
	"AT_SetLogged":       "SET LOGGED",
	"AT_SetTableSpace":   "SET TABLESPACE",
	"AT_SetAccessMethod": "SET ACCESS METHOD",
	"AT_SetExpression":   "SET EXPRESSION",
}

func alterCommandFields(operation *migrationOperation, command any) any {
	definition := field(command, "def")
	name := field(command, "name")
	subtype, _ := stringOf(field(command, "subtype"))
	switch subtype {
	case "AT_AddColumn":
		column := field(definition, "ColumnDef")
		operation.Kind = "add-column"
		operation.describeColumnDefinition(column)
		return field(column, "location")
	case "AT_AlterColumnType":
		operation.Kind = "alter-column-type"
		operation.ColumnName = optionalText(name)
		operation.Type = describeType(field(definition, "ColumnDef", "typeName"))
		operation.HasUsing = truthy(field(definition, "ColumnDef", "raw_default"))
		return field(definition, "ColumnDef", "location")
	case "AT_SetNotNull":
		operation.Kind, operation.ColumnName = "set-not-null", optionalText(name)
	case "AT_AddConstraint":
		constraint := field(definition, "Constraint")
		operation.Kind = "add-constraint"
		operation.describeConstraint(constraint)
		return field(constraint, "location")
	case "AT_ValidateConstraint":
		operation.Kind, operation.ConstraintName = "validate-constraint", optionalText(name)
	case "AT_DropConstraint":
		operation.Kind, operation.ConstraintName = "drop-constraint", optionalText(name)
	case "AT_DropColumn":
		operation.Kind, operation.ColumnName = "drop-column", optionalText(name)
	case "AT_AddInherit":
		operation.Kind, operation.Subtype = "alter-table-other", optionalText(field(command, "subtype"))
		operation.PostgresInheritanceParent = relationIdentity(field(definition, "RangeVar"))
	case "AT_AttachPartition":
		operation.Kind, operation.Subtype = "alter-table-other", optionalText(field(command, "subtype"))
		operation.PostgresPartitionChild = relationIdentity(field(definition, "PartitionCmd", "name"))
	case "AT_DetachPartition":
		operation.Kind = "lock-table-access-exclusive"
		operation.Command = someText("DETACH PARTITION")
		operation.Concurrent = truthy(field(definition, "PartitionCmd", "concurrent"))
	default:
		if label, ok := storageCommands[subtype]; ok {
			operation.Kind, operation.Command = "table-rewrite-command", someText(label)
			break
		}
		operation.Kind, operation.Subtype = "alter-table-other", optionalText(field(command, "subtype"))
		operation.ColumnName = nullableText(name)
		operation.allowsQueries = takesShareUpdateExclusiveLock(subtype, definition)
	}
	return nil
}

// takesShareUpdateExclusiveLock covers the settings the ALTER TABLE manual lists at that level: statistics targets,
// attribute options, CLUSTER ON and every storage parameter except user_catalog_table.
func takesShareUpdateExclusiveLock(subtype string, definition any) bool {
	switch subtype {
	case "AT_SetStatistics", "AT_SetOptions", "AT_ResetOptions", "AT_ClusterOn", "AT_DropCluster":
		return true
	case "AT_SetRelOptions", "AT_ResetRelOptions":
		for _, option := range items(field(definition, "List", "items")) {
			if field(option, "DefElem", "defname") == "user_catalog_table" {
				return false
			}
		}
		return true
	}
	return false
}

type operationBase struct {
	file           string
	sql            string
	dynamic        bool
	statementStart int
}

func (b operationBase) operation(kind string) *migrationOperation {
	operation := createOperation(kind, b.file)
	operation.SQL = someText(b.sql)
	operation.Dynamic = b.dynamic
	operation.StatementStart = number{set: true, value: float64(b.statementStart)}
	return operation
}

func single(operation *migrationOperation) []unplaced {
	return []unplaced{{operation: operation}}
}

func postgresOperations(statement postgresStatement, base operationBase) []unplaced {
	node := statement.node
	body := field(node, statement.kind)
	switch statement.kind {
	case "DoStmt":
		operation := base.operation("unparsed")
		operation.Command = someText("DO")
		return single(operation)
	case "CreateStmt":
		operation := base.operation("create-table")
		operation.setRelation(field(body, "relation"))
		operation.CreateIfAbsent = truthy(field(body, "if_not_exists"))
		operation.Columns = []createdColumn{}
		for _, element := range items(field(body, "tableElts")) {
			if column := field(element, "ColumnDef"); truthy(column) {
				operation.Columns = append(operation.Columns, createdColumn{
					Name: nullableText(field(column, "colname")), Type: describeType(field(column, "typeName")),
				})
			}
		}
		return single(operation)
	case "CreateTableAsStmt":
		operation := base.operation("create-table")
		operation.setRelation(field(body, "into", "rel"))
		operation.CreateIfAbsent = truthy(field(body, "if_not_exists"))
		return single(operation)
	case "IndexStmt":
		operation := base.operation("create-index")
		relation := field(body, "relation")
		operation.setRelation(relation)
		operation.Index = nullableText(field(body, "idxname"))
		operation.IndexSchema = optionalText(field(relation, "schemaname"))
		operation.Concurrent = truthy(field(body, "concurrent"))
		operation.Unique = truthy(field(body, "unique"))
		// `CREATE INDEX ... ON ONLY parent` cannot be concurrent; it is the documented partitioned-table recipe.
		operation.OnlyParent = field(relation, "inh") != true
		return single(operation)
	case "DropStmt":
		return dropOperations(body, base)
	case "DropdbStmt":
		return single(base.operation("drop-database"))
	case "CreateDomainStmt", "AlterDomainStmt":
		return single(domainOperation(statement.kind, body, base))
	case "AlterTableStmt":
		if field(body, "objtype") != "OBJECT_TABLE" {
			return single(base.operation("other"))
		}
		result := []unplaced{}
		for _, entry := range items(field(body, "cmds")) {
			operation := base.operation("")
			operation.setRelation(field(body, "relation"))
			location := alterCommandFields(operation, field(entry, "AlterTableCmd"))
			result = append(result, unplaced{operation: operation, location: location})
		}
		return result
	case "RenameStmt":
		return single(renameOperation(body, base))
	case "TruncateStmt":
		result := []unplaced{}
		for _, relation := range items(field(body, "relations")) {
			operation := base.operation("truncate")
			operation.setRelation(field(relation, "RangeVar"))
			result = append(result, unplaced{operation: operation})
		}
		return result
	case "VariableSetStmt":
		return single(settingsOperation(base, variableSettings(body), "other"))
	case "SelectStmt":
		// SELECT ... INTO creates its target, like CREATE TABLE AS.
		if target := field(body, "intoClause", "rel"); target != nil {
			operation := base.operation("create-table")
			operation.setRelation(target)
			return single(operation)
		}
		return single(settingsOperation(base, selectedSettings(body), "data"))
	case "TransactionStmt":
		return single(transactionOperation(body, base))
	case "RefreshMatViewStmt":
		operation := base.operation("lock-table-access-exclusive")
		operation.Command = someText("REFRESH MATERIALIZED VIEW")
		operation.Concurrent = truthy(field(body, "concurrent"))
		operation.setRelation(field(body, "relation"))
		return single(operation)
	case "AlterObjectSchemaStmt":
		if field(body, "objectType") == "OBJECT_DOMAIN" {
			return single(renamedDomain(body, base, "move", "newschema"))
		}
		operation := base.operation("other")
		operation.setRelation(field(body, "relation"))
		if field(body, "objectType") == "OBJECT_TABLE" {
			operation.PostgresNewSchema = optionalText(field(body, "newschema"))
		}
		return single(operation)
	case "LockStmt":
		if mode, _ := field(body, "mode").(float64); mode != pgAccessExclusiveLock {
			return single(base.operation("other"))
		}
		result := []unplaced{}
		for _, relation := range items(field(body, "relations")) {
			operation := base.operation("lock-table-access-exclusive")
			operation.OnlyParent = field(relation, "RangeVar", "inh") != true
			operation.PostgresLockNowait = truthy(field(body, "nowait"))
			operation.setRelation(field(relation, "RangeVar"))
			result = append(result, unplaced{operation: operation})
		}
		return result
	case "VacuumStmt":
		return vacuumOperations(body, base)
	case "ClusterStmt":
		operation := base.operation("table-rewrite-command")
		operation.Command = someText("CLUSTER")
		operation.setRelation(field(body, "relation"))
		return single(operation)
	case "ReindexStmt":
		operation := base.operation("table-rewrite-command")
		operation.Command = someText("REINDEX")
		operation.setRelation(field(body, "relation"))
		operation.Concurrent = enabledOption(items(field(body, "params")), "concurrently")
		return single(operation)
	case "CreateTrigStmt":
		operation := base.operation("alter-table-other")
		operation.setRelation(field(body, "relation"))
		operation.Subtype = someText("trigger")
		return single(operation)
	}
	if dataStatements[statement.kind] {
		return single(base.operation("data"))
	}
	return single(base.operation("other"))
}

func settingsOperation(base operationBase, found settings, otherwise string) *migrationOperation {
	kind := otherwise
	if found.lockTimeout != nil && found.lockTimeout.Value == "enabled" {
		kind = "set-lock-timeout"
	}
	operation := base.operation(kind)
	operation.ChangesSearchPath = found.changesSearchPath
	operation.LockTimeout = found.lockTimeout
	return operation
}

var enabledWord = jsre.MustCompile(`^(?:true|on|yes|1)$`, "i")

func enabledOption(options []any, name string) bool {
	var option any
	for _, entry := range options {
		if field(entry, "DefElem", "defname") == name {
			option = field(entry, "DefElem")
			break
		}
	}
	if option == nil {
		return false
	}
	value := field(option, "arg")
	if value == nil {
		return true
	}
	if integer := field(value, "Integer"); truthy(integer) {
		return field(integer, "ival") == float64(1)
	}
	word, _ := stringOf(field(value, "String", "sval"))
	return enabledWord.Test(word)
}

func vacuumOperations(body any, base operationBase) []unplaced {
	if !enabledOption(items(field(body, "options")), "full") {
		return single(base.operation("other"))
	}
	// No explicit relations means a single database-wide VACUUM.
	targets := items(field(body, "rels"))
	if len(targets) == 0 {
		targets = []any{nil}
	}
	result := []unplaced{}
	for _, target := range targets {
		operation := base.operation("table-rewrite-command")
		operation.Command = someText("VACUUM FULL")
		operation.setRelation(field(target, "VacuumRelation", "relation"))
		result = append(result, unplaced{operation: operation})
	}
	return result
}

func dropOperations(body any, base operationBase) []unplaced {
	names := []droppedIndex{}
	for _, object := range items(field(body, "objects")) {
		names = append(names, objectNames(object)...)
	}
	switch field(body, "removeType") {
	case "OBJECT_DOMAIN":
		return droppedDomains(body, base)
	case "OBJECT_SCHEMA":
		if field(body, "behavior") == "DROP_CASCADE" {
			return single(base.operation("drop-schema-cascade"))
		}
	case "OBJECT_TABLE":
		result := []unplaced{}
		for _, name := range names {
			operation := base.operation("drop-table")
			operation.Table, operation.TableSchema = name.Name, name.Schema
			result = append(result, unplaced{operation: operation})
		}
		return result
	case "OBJECT_INDEX":
		operation := base.operation("drop-index")
		operation.Concurrent = truthy(field(body, "concurrent"))
		operation.Index = nullValue
		if len(names) > 0 {
			operation.Index, operation.IndexSchema = names[0].Name, names[0].Schema
		}
		operation.DropIndexes = names
		operation.DropCascade = field(body, "behavior") == "DROP_CASCADE"
		return single(operation)
	}
	return single(base.operation("other"))
}

func renameOperation(body any, base operationBase) *migrationOperation {
	renameType := field(body, "renameType")
	var operation *migrationOperation
	switch {
	case renameType == "OBJECT_TABCONSTRAINT":
		operation = base.operation("rename-constraint")
		operation.setRelation(field(body, "relation"))
		operation.ConstraintName = optionalText(field(body, "subname"))
	case renameType == "OBJECT_COLUMN" && field(body, "relationType") == "OBJECT_TABLE":
		operation = base.operation("rename-column")
		operation.setRelation(field(body, "relation"))
		operation.ColumnName = optionalText(field(body, "subname"))
	case renameType == "OBJECT_TABLE":
		operation = base.operation("rename-table")
		operation.setRelation(field(body, "relation"))
	case renameType == "OBJECT_DOMAIN":
		return renamedDomain(body, base, "rename", "newname")
	default:
		return base.operation("other")
	}
	operation.NewName = optionalText(field(body, "newname"))
	return operation
}

var savepointActions = map[string]string{
	"TRANS_STMT_SAVEPOINT": "create", "TRANS_STMT_ROLLBACK_TO": "rollback", "TRANS_STMT_RELEASE": "release",
}

func transactionOperation(body any, base operationBase) *migrationOperation {
	kind, _ := stringOf(field(body, "kind"))
	switch kind {
	case "TRANS_STMT_BEGIN", "TRANS_STMT_START":
		return base.operation("transaction-begin")
	case "TRANS_STMT_COMMIT", "TRANS_STMT_ROLLBACK":
		operation := base.operation("transaction-end")
		operation.TransactionRollback = kind == "TRANS_STMT_ROLLBACK"
		operation.TransactionChain = truthy(field(body, "chain"))
		return operation
	}
	operation := base.operation("other")
	if action, ok := savepointActions[kind]; ok {
		if name, _ := stringOf(field(body, "savepoint_name")); name != "" {
			operation.SavepointAction, operation.SavepointName = someText(action), someText(name)
		}
	}
	return operation
}

var unlocatedCommandKinds = map[string]bool{
	"drop-column": true, "set-not-null": true, "validate-constraint": true, "drop-constraint": true,
	"alter-table-other": true,
}

// findName is the UTF-16 offset of identifier `name` (quoted exactly, or unquoted case-insensitively) at or after
// `from`, else -1.
func findName(statement *sourceText, input *jsre.Input, name string, from int) int {
	if from > statement.length() {
		return -1
	}
	quoted, err := jsre.Compile(`"`+system.EscapeRegExp(strings.ReplaceAll(name, `"`, `""`))+`"`, "g")
	if err != nil {
		return -1
	}
	unquoted, err := jsre.Compile(`(?<![\w$"])`+system.EscapeRegExp(name)+`(?![\w$"])`, "gi")
	if err != nil {
		return -1
	}
	start := statement.byteOffset(from)
	best := -1
	if match := quoted.ExecInput(input, start); match != nil {
		best = match.Index
	}
	if match := unquoted.ExecInput(input, start); match != nil && (best == -1 || match.Index < best) {
		best = match.Index
	}
	if best == -1 {
		return -1
	}
	return statement.charOffset(best)
}

func isLocation(value any) (int, bool) {
	location, ok := value.(float64)
	if !ok || location < 0 || location != math.Trunc(location) {
		return 0, false
	}
	return int(location), true
}

func extractPostgres(sqlText string, file string, mapOffset offsetMapper) (sqlExtraction, error) {
	source := newSourceText(sqlText)
	statements, err := parsePostgresStatements(source)
	if err != nil {
		return sqlExtraction{}, err
	}
	statementCount := len(statements)
	statements, err = expandDoStatements(statements)
	if err != nil {
		return sqlExtraction{}, err
	}
	operations := []*migrationOperation{}
	for _, statement := range statements {
		statementText := newSourceText(statement.text)
		statementInput := jsre.NewInput(statement.text)
		cursor := 0
		if relation := field(statement.node, "AlterTableStmt", "relation"); relation != nil {
			location, _ := field(relation, "location").(float64)
			relname, _ := stringOf(field(relation, "relname"))
			cursor = statementText.parserOffset(int(location)) + jskit.Length(relname)
		}
		// Sub-commands without a parser location (DROP COLUMN, SET NOT NULL, ...) are placed at their name.
		commandOffset := func(location any, operation *migrationOperation) int {
			if offset, ok := isLocation(location); ok {
				cursor = statementText.parserOffset(offset)
				return statement.start + cursor
			}
			name := nullValue
			if unlocatedCommandKinds[operation.Kind] {
				name = operation.ColumnName
				if name.nullish() {
					name = operation.ConstraintName
				}
			}
			found := -1
			if name.truthy() {
				found = findName(statementText, statementInput, name.value, cursor)
			}
			if found == -1 {
				return statement.start
			}
			cursor = found + 1
			return statement.start + found
		}
		base := operationBase{file: file, sql: statement.text, dynamic: containsPlaceholder(someText(statement.text)), statementStart: statement.start}
		var fields []unplaced
		if statement.err != nil {
			operation := base.operation("unparsed")
			parsed := *statement.err
			operation.ParseError = &parsed
			fields = single(operation)
		} else {
			fields = postgresOperations(statement, base)
		}
		for _, entry := range fields {
			entry.operation.inDoBlock = statement.inDo
			entry.operation.place(mapOffset(commandOffset(entry.location, entry.operation)))
			if failure := entry.operation.ParseError; failure != nil {
				relocateParseError(failure, source.lineStarts, mapOffset)
			}
			operations = append(operations, entry.operation)
		}
	}
	return sqlExtraction{operations: operations, statementCount: statementCount}, nil
}

// relocateParseError moves a parse error from a position in the statements' text to the same one in the file.
func relocateParseError(failure *parseError, lineStarts []int, mapOffset offsetMapper) {
	lineStart := 0
	if line := int(failure.Line) - 1; line >= 0 && line < len(lineStarts) {
		lineStart = lineStarts[line]
	}
	mapped := mapOffset(lineStart + int(failure.Column) - 1)
	failure.Line, failure.Column = mapped.line, mapped.column
}

var (
	mysqlDropTemporary    = jsre.MustCompile(`^DROP\s+TEMPORARY\b`, "i")
	mysqlTransactionStart = jsre.MustCompile(`^\s*(?:START\s+TRANSACTION|BEGIN)\b`, "i")
	mysqlTransactionEnd   = jsre.MustCompile(`^\s*(?:COMMIT|ROLLBACK)\b`, "i")
	mysqlData             = jsre.MustCompile(`^\s*(?:INSERT|UPDATE|DELETE|REPLACE|SELECT|SET|CALL|WITH)\b`, "i")
)

func pointerText(value *string) text {
	if value == nil {
		return nullValue
	}
	return someText(*value)
}

// mysqlActionFields fills the fields of one ALTER TABLE action: one operation, or two for a renaming CHANGE.
func mysqlActionFields(action model.AlterAction, next func() *migrationOperation) []*migrationOperation {
	operation := next()
	switch action.Type {
	case model.AlterActionAddColumn:
		operation.Kind, operation.ColumnName = "add-column", pointerText(action.Column)
		operation.NotNull, operation.HasDefault, operation.Serial = action.NotNull, action.HasDefault, action.AutoIncrement
	case model.AlterActionDropColumn:
		operation.Kind, operation.ColumnName = "drop-column", pointerText(action.Column)
	case model.AlterActionRenameColumn:
		operation.Kind, operation.ColumnName, operation.NewName = "rename-column", pointerText(action.Column), pointerText(action.NewName)
	case model.AlterActionModifyColumn:
		operation.Kind, operation.ColumnName = "alter-column-type", pointerText(action.Column)
	case model.AlterActionChangeColumn:
		renamed := action.NewName != nil && *action.NewName != "" && action.Column != nil && *action.Column != "" &&
			jskit.ToLowerCase(*action.NewName) != jskit.ToLowerCase(*action.Column)
		changed := pointerText(action.NewName)
		if changed.nullish() {
			changed = pointerText(action.Column)
		}
		if !renamed {
			operation.Kind, operation.ColumnName = "alter-column-type", changed
			return []*migrationOperation{operation}
		}
		operation.Kind, operation.ColumnName, operation.NewName = "rename-column", pointerText(action.Column), pointerText(action.NewName)
		change := next()
		change.Kind, change.ColumnName = "alter-column-type", changed
		return []*migrationOperation{operation, change}
	case model.AlterActionDropPrimaryKey:
		operation.Kind = "drop-primary-key"
	case model.AlterActionConvertCharset:
		operation.Kind = "convert-charset"
	case model.AlterActionAddIndex:
		operation.Kind, operation.Unique = "create-index", action.Unique
	case model.AlterActionAddConstraint:
		operation.Kind, operation.ConstraintType = "add-constraint", someText("other")
		if action.PrimaryKey {
			operation.ConstraintType = someText("primary")
		}
	case model.AlterActionDropIndex:
		operation.Kind, operation.Index = "drop-index", pointerText(action.Index)
	case model.AlterActionRenameTable:
		operation.Kind, operation.NewName = "rename-table", pointerText(action.NewName)
	default:
		operation.Kind, operation.Subtype = "alter-table-other", someText(string(action.Type))
	}
	return []*migrationOperation{operation}
}

func mysqlTokenUpper(tokens []model.MysqlToken, index int) string {
	if index < len(tokens) {
		return tokens[index].Upper
	}
	return ""
}

// mysqlTokenName is the name a token spells, with ANSI_QUOTES names unquoted.
func mysqlTokenName(token model.MysqlToken) string {
	if token.Type == model.MysqlTokenTypeString && len(token.Value) >= 2 && token.Value[0] == '"' {
		return strings.ReplaceAll(token.Value[1:len(token.Value)-1], `""`, `"`)
	}
	return token.Value
}

// describeMysqlCreateTable reads the created table's whole name: "users-new" cut to "users" would make a later drop of
// the existing users table look safe.
func describeMysqlCreateTable(operation *migrationOperation, tokens []model.MysqlToken) bool {
	position := 1
	if mysqlTokenUpper(tokens, position) == "TEMPORARY" {
		position++
	}
	if mysqlTokenUpper(tokens, 0) != "CREATE" || mysqlTokenUpper(tokens, position) != "TABLE" {
		return false
	}
	position++
	ifAbsent := mysqlTokenUpper(tokens, position) == "IF" && mysqlTokenUpper(tokens, position+1) == "NOT" &&
		mysqlTokenUpper(tokens, position+2) == "EXISTS"
	if ifAbsent {
		position += 3
	}
	if !operation.setMysqlTable(tokens, position) {
		return false
	}
	operation.Kind, operation.CreateIfAbsent = "create-table", ifAbsent
	return true
}

func (o *migrationOperation) setMysqlTable(tokens []model.MysqlToken, position int) bool {
	if position >= len(tokens) || tokens[position].Type == model.MysqlTokenTypePunct {
		return false
	}
	o.Table = someText(mysqlTokenName(tokens[position]))
	if mysqlTokenUpper(tokens, position+1) == "." && position+2 < len(tokens) {
		o.TableSchema, o.Table = o.Table, someText(mysqlTokenName(tokens[position+2]))
	}
	return true
}

func describeMysqlTruncate(operation *migrationOperation, tokens []model.MysqlToken) bool {
	position := 1
	if mysqlTokenUpper(tokens, position) == "TABLE" {
		position++
	}
	if mysqlTokenUpper(tokens, 0) != "TRUNCATE" || !operation.setMysqlTable(tokens, position) {
		return false
	}
	operation.Kind = "truncate"
	return true
}

// isMysqlGeneratedColumn: a generated column is computed for every row, so NOT NULL needs no default. The action starts
// at the first token.
func isMysqlGeneratedColumn(tokens []model.MysqlToken) bool {
	depth := 0
	for index, token := range tokens {
		switch {
		case token.Type == model.MysqlTokenTypePunct && token.Value == "(":
			depth++
		case token.Type == model.MysqlTokenTypePunct && token.Value == ")":
			depth--
		case depth == 0 && token.Type == model.MysqlTokenTypePunct && token.Value == ",":
			return false
		case depth == 0 && token.Type == model.MysqlTokenTypeWord && token.Upper == "AS" && mysqlTokenUpper(tokens, index+1) == "(":
			return true
		}
	}
	return false
}

// mysqlSchema is the schema a statement names; an unqualified name leaves it undefined, as in the other dialects.
func mysqlSchema(schema *string) text {
	if schema == nil {
		return text{}
	}
	return someText(*schema)
}

func otherMysqlFields(operation *migrationOperation, statementText string) {
	tokens := sql.TokenizeRange(statementText, 0, len(statementText))
	if describeMysqlCreateTable(operation, tokens) || describeMysqlTruncate(operation, tokens) {
		return
	}
	if mysqlTokenUpper(tokens, 0) == "DROP" && (mysqlTokenUpper(tokens, 1) == "DATABASE" || mysqlTokenUpper(tokens, 1) == "SCHEMA") {
		operation.Kind = "drop-database"
		return
	}
	// MySQL commits implicitly around DDL, so transactions only matter for data statements; they are tracked anyway.
	switch {
	case mysqlTransactionStart.Test(statementText):
		operation.Kind = "transaction-begin"
	case mysqlTransactionEnd.Test(statementText):
		operation.Kind = "transaction-end"
	case mysqlData.Test(statementText):
		operation.Kind = "data"
	default:
		operation.Kind = "other"
	}
}

func extractMysql(sqlText string, file string, mapOffset offsetMapper) sqlExtraction {
	source := newSourceText(sqlText)
	operations := []*migrationOperation{}
	statements := sql.ParseMysqlStatements(sqlText)
	for _, statement := range statements {
		start := source.charOffset(statement.Start)
		newOperation := func() *migrationOperation {
			operation := createOperation("", file)
			operation.SQL = someText(statement.Text)
			operation.Dynamic = containsPlaceholder(operation.SQL)
			operation.StatementStart = number{set: true, value: float64(start)}
			operation.StatementKind = someText(string(statement.Kind))
			return operation
		}
		withOptions := func(operation *migrationOperation) {
			operation.Algorithm, operation.Lock = pointerText(statement.Algorithm), pointerText(statement.Lock)
		}
		place := func(operation *migrationOperation, offset int) {
			operation.place(mapOffset(offset))
			operations = append(operations, operation)
		}
		switch statement.Kind {
		case model.StatementKindAlterTable:
			for _, action := range statement.Actions {
				offset := start
				if action.Start != nil {
					offset = source.charOffset(*action.Start)
				}
				generated := action.Type == model.AlterActionAddColumn && action.NotNull && action.Start != nil &&
					isMysqlGeneratedColumn(sql.TokenizeRange(statement.Text, *action.Start-statement.Start, len(statement.Text)))
				for _, operation := range mysqlActionFields(action, newOperation) {
					operation.Table, operation.TableSchema = someText(statement.Table), mysqlSchema(statement.Schema)
					operation.GeneratedStored = generated
					withOptions(operation)
					place(operation, offset)
				}
			}
		case model.StatementKindCreateIndex:
			operation := newOperation()
			operation.Kind, operation.Table, operation.Index, operation.Unique = "create-index", someText(statement.Table), pointerText(statement.Index), statement.Unique
			operation.TableSchema = mysqlSchema(statement.Schema)
			withOptions(operation)
			place(operation, start)
		case model.StatementKindDropIndex:
			operation := newOperation()
			operation.Kind, operation.Table, operation.Index = "drop-index", someText(statement.Table), pointerText(statement.Index)
			operation.TableSchema = mysqlSchema(statement.Schema)
			withOptions(operation)
			place(operation, start)
		case model.StatementKindDropTable:
			// DROP TEMPORARY TABLE can only drop a table of this session.
			if mysqlDropTemporary.Test(statement.Text) {
				operation := newOperation()
				operation.Kind = "other"
				place(operation, start)
				break
			}
			for _, table := range statement.Tables {
				operation := newOperation()
				operation.Kind, operation.Table = "drop-table", someText(table.Table)
				operation.TableSchema = mysqlSchema(table.Schema)
				place(operation, start)
			}
		case model.StatementKindRenameTable:
			for _, rename := range statement.Renames {
				operation := newOperation()
				operation.Kind, operation.Table, operation.NewName = "rename-table", someText(rename.From.Table), someText(rename.To.Table)
				operation.TableSchema, operation.mysqlNewSchema = mysqlSchema(rename.From.Schema), mysqlSchema(rename.To.Schema)
				place(operation, start)
			}
		default:
			operation := newOperation()
			otherMysqlFields(operation, statement.Text)
			place(operation, start)
		}
	}
	return sqlExtraction{operations: operations, statementCount: len(statements)}
}
